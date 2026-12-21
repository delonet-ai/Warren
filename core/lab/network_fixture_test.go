package lab

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const networkFixtureHome = "/etc/warren-w3-fault-lab/network"

// This test-only process is manually launched in a dedicated R5S network
// namespace. The ordinary offline test suite never opens network listeners.
// No runtime CLI/config/environment setting can activate this helper.
func TestW3NetworkFixture(t *testing.T) {
	mode := os.Getenv("WARREN_W3_NETWORK_FIXTURE")
	if mode == "" {
		t.Skip("только для явно запущенного изолированного аппаратного стенда")
	}
	if os.Geteuid() != 0 || privateDir(networkFixtureHome) != nil {
		t.Fatal("нужен приватный каталог аппаратного стенда")
	}
	socket := filepath.Join(networkFixtureHome, "fixture.sock")
	if mode == "stats" || mode == "client-stats" {
		if mode == "client-stats" {
			socket = filepath.Join(networkFixtureHome, "client.sock")
		}
		c, e := net.Dial("unix", socket)
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		data, e := io.ReadAll(io.LimitReader(c, 4096))
		if e != nil {
			t.Fatal(e)
		}
		fmt.Print(string(data))
		return
	}
	if mode != "serve" && mode != "client" && mode != "probe6" {
		t.Fatal("неизвестный режим фикстуры")
	}
	self, e := os.Readlink("/proc/self/ns/net")
	if e != nil {
		t.Fatal(e)
	}
	init, e := os.Readlink("/proc/1/ns/net")
	if e != nil || self == init {
		t.Fatal("сервер запрещён в основной сети роутера")
	}
	ifs, e := net.Interfaces()
	if e != nil {
		t.Fatal(e)
	}
	peer := false
	peerName := "w3peer0"
	if mode == "client" || mode == "probe6" {
		peerName = "w3lanpeer"
	}
	for _, iface := range ifs {
		if iface.Name != "lo" && iface.Name != peerName {
			t.Fatal("в namespace найден посторонний интерфейс")
		}
		if iface.Name == peerName {
			peer = true
		}
	}
	if !peer {
		t.Fatal("не найден выделенный veth peer")
	}
	if mode == "probe6" {
		c, e := net.DialTimeout("tcp6", "[2001:db8:5743::77]:45991", 500*time.Millisecond)
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(time.Second))
		if _, e = io.WriteString(c, "public-new-flow\n"); e != nil {
			t.Fatal(e)
		}
		buffer := make([]byte, 64)
		if _, e = c.Read(buffer); e != nil {
			t.Fatal(e)
		}
		return
	}
	if mode == "client" {
		runW3FixtureClient(t)
		return
	}
	if _, e = os.Lstat(socket); !os.IsNotExist(e) {
		t.Fatal("Unix socket уже существует")
	}
	counts := map[string]*atomic.Uint64{}
	closers := []io.Closer{}
	defer func() {
		for _, c := range closers {
			_ = c.Close()
		}
		_ = os.Remove(socket)
	}()
	for _, endpoint := range []struct{ network, address, key string }{
		{"tcp4", "198.51.100.77:45991", "tcp4"},
		{"tcp6", "[2001:db8:5743::77]:45991", "tcp6"},
	} {
		connections, messages := new(atomic.Uint64), new(atomic.Uint64)
		counts[endpoint.key+"_connections"], counts[endpoint.key+"_messages"] = connections, messages
		listener, e := net.Listen(endpoint.network, endpoint.address)
		if e != nil {
			t.Fatal(e)
		}
		closers = append(closers, listener)
		go func() {
			for {
				c, e := listener.Accept()
				if e != nil {
					return
				}
				connections.Add(1)
				go func() {
					defer c.Close()
					scanner := bufio.NewScanner(c)
					scanner.Buffer(make([]byte, 1024), 1024)
					for scanner.Scan() {
						messages.Add(1)
						if _, e := io.WriteString(c, "ok\n"); e != nil {
							return
						}
					}
				}()
			}
		}()
	}
	for _, endpoint := range []struct{ network, address, key string }{
		{"udp4", "198.51.100.77:45992", "udp4_messages"},
		{"udp6", "[2001:db8:5743::77]:45992", "udp6_messages"},
	} {
		messages := new(atomic.Uint64)
		counts[endpoint.key] = messages
		conn, e := net.ListenPacket(endpoint.network, endpoint.address)
		if e != nil {
			t.Fatal(e)
		}
		closers = append(closers, conn)
		go func() {
			buffer := make([]byte, 1024)
			for {
				_, peer, e := conn.ReadFrom(buffer)
				if e != nil {
					return
				}
				messages.Add(1)
				_, _ = conn.WriteTo([]byte("ok"), peer)
			}
		}()
	}
	stats, e := net.Listen("unix", socket)
	if e != nil {
		t.Fatal(e)
	}
	closers = append(closers, stats)
	if e = os.Chmod(socket, 0600); e != nil {
		t.Fatal(e)
	}
	go func() {
		for {
			c, e := stats.Accept()
			if e != nil {
				return
			}
			values := map[string]uint64{}
			for key, value := range counts {
				values[key] = value.Load()
			}
			_ = json.NewEncoder(c).Encode(values)
			_ = c.Close()
		}
	}()
	fmt.Println("W3_FIXTURE_READY")
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	<-ctx.Done()
}

func runW3FixtureClient(t *testing.T) {
	t.Helper()
	socket := filepath.Join(networkFixtureHome, "client.sock")
	if _, e := os.Lstat(socket); !os.IsNotExist(e) {
		t.Fatal("client socket уже существует")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	values := map[string]*atomic.Uint64{}
	type stream struct{ network, address, key string }
	for _, target := range []stream{{"tcp6", "[2001:db8:5743::77]:45991", "tcp6"}, {"udp6", "[2001:db8:5743::77]:45992", "udp6"}} {
		c, e := net.DialTimeout(target.network, target.address, time.Second)
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		sent, replies, closed := new(atomic.Uint64), new(atomic.Uint64), new(atomic.Uint64)
		values[target.key+"_sent"], values[target.key+"_replies"], values[target.key+"_closed"] = sent, replies, closed
		go func() {
			buffer := make([]byte, 64)
			for ctx.Err() == nil {
				_ = c.SetDeadline(time.Now().Add(300 * time.Millisecond))
				if _, e := io.WriteString(c, "public-established-flow\n"); e != nil {
					closed.Store(1)
					return
				}
				sent.Add(1)
				n, e := c.Read(buffer)
				if n > 0 {
					replies.Add(1)
				}
				if e != nil {
					if nerr, ok := e.(net.Error); !ok || !nerr.Timeout() {
						closed.Store(1)
						return
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(80 * time.Millisecond):
				}
			}
		}()
	}
	stats, e := net.Listen("unix", socket)
	if e != nil {
		t.Fatal(e)
	}
	defer stats.Close()
	defer os.Remove(socket)
	if e = os.Chmod(socket, 0600); e != nil {
		t.Fatal(e)
	}
	go func() {
		for {
			c, e := stats.Accept()
			if e != nil {
				return
			}
			snapshot := map[string]uint64{}
			for k, v := range values {
				snapshot[k] = v.Load()
			}
			_ = json.NewEncoder(c).Encode(snapshot)
			_ = c.Close()
		}
	}()
	fmt.Println("W3_CLIENT_READY")
	<-ctx.Done()
}
