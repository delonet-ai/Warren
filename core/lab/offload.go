package lab

import "encoding/json"

// A disabled UCI option is insufficient if fw4 has not reloaded: an existing
// kernel flowtable can still bypass the forward hook. Admission never removes
// foreign tables. The responsible platform owner must first remove offload.
func (c *Controller) kernelFlowOffload() (bool, error) {
	b, e := c.run([]string{"nft", "-j", "list", "ruleset"}, nil)
	if e != nil {
		return false, failure(4, "не удалось проверить flow offload в ядре")
	}
	var doc struct {
		NFTables []map[string]json.RawMessage `json:"nftables"`
	}
	if json.Unmarshal(b, &doc) != nil || doc.NFTables == nil {
		return false, failure(4, "неверный inventory flow offload")
	}
	for _, entry := range doc.NFTables {
		if raw, found := entry["flowtable"]; found && string(raw) != "null" {
			return true, nil
		}
	}
	return false, nil
}
