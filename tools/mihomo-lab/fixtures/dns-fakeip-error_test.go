package dns

import (
	"context"
	"net/netip"
	"testing"

	"github.com/metacubex/mihomo/component/fakeip"
	"github.com/metacubex/mihomo/component/profile/cachefile"
	C "github.com/metacubex/mihomo/constant"
	icontext "github.com/metacubex/mihomo/context"
	D "github.com/miekg/dns"
)

func TestWarrenFakeIPWriteFailureSERVFAIL(t *testing.T) {
	C.SetHomeDir(t.TempDir())
	cache := cachefile.Cache()
	db := cache.DB
	cache.DB = nil
	defer func() {
		cache.DB = db
		if db != nil {
			_ = db.Close()
		}
	}()
	v4, err := fakeip.New(fakeip.Options{IPNet: netip.MustParsePrefix("198.18.0.0/24"), Persistence: true})
	if err != nil {
		t.Fatal(err)
	}
	v6, err := fakeip.New(fakeip.Options{IPNet: netip.MustParsePrefix("2001:db8::/120"), Persistence: true})
	if err != nil {
		t.Fatal(err)
	}
	h := withFakeIP(&fakeip.Skipper{}, v4, v6, 1)(func(*icontext.DNSContext, *D.Msg) (*D.Msg, error) {
		t.Fatal("unexpected resolver fallback")
		return nil, nil
	})
	for _, typ := range []uint16{D.TypeA, D.TypeAAAA} {
		req := new(D.Msg)
		req.SetQuestion("uncommitted.example.test.", typ)
		answer, err := h(icontext.NewDNSContext(context.Background()), req)
		if err != nil || answer == nil || answer.Rcode != D.RcodeServerFailure || len(answer.Answer) != 0 {
			t.Fatalf("want SERVFAIL without an uncommitted address: %v %v", answer, err)
		}
	}
}
