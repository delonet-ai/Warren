package maintenance

import (
	"maps"
	"slices"

	"warren/core/routing"
)

const aclPath = "/usr/share/rpcd/acl.d/luci-app-warren2.json"

// Only the Warren application group can travel with the application. Neither
// the updater's own permissions nor general file or ubus access are in scope.
func validACL(data []byte) bool {
	type permissions struct {
		Ubus map[string][]string `json:"ubus"`
		File map[string][]string `json:"file"`
		CGI  []string            `json:"cgi-io"`
	}
	var groups map[string]struct {
		Description string      `json:"description"`
		Read        permissions `json:"read"`
		Write       permissions `json:"write"`
	}
	if len(data) > 8192 || routing.DecodeObject(data, &groups) != nil || len(groups) != 1 {
		return false
	}
	group, ok := groups["luci-app-warren2"]
	if !ok || group.Description == "" || len(group.Read.File) != 0 || len(group.Read.CGI) != 0 {
		return false
	}
	equal := func(a, b []string) bool { slices.Sort(a); slices.Sort(b); return slices.Equal(a, b) }
	return maps.EqualFunc(group.Read.Ubus, map[string][]string{"warren2": {"services", "overview", "explain"}}, equal) &&
		maps.EqualFunc(group.Write.Ubus, map[string][]string{"warren2": {"vpn_credentials", "service_plan", "service_run", "expand", "install", "start", "prepare", "commit", "progress", "entries"}}, equal) &&
		equal(group.Write.CGI, []string{"upload", "download"}) &&
		maps.EqualFunc(group.Write.File, map[string][]string{
			"/tmp/warren-transfer/incoming": {"write"},
			"/tmp/warren-transfer/outgoing": {"read"},
		}, equal)
}
