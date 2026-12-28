package pansou

func verifiedFirst(batch []SearchItem) []SearchItem {
	out := make([]SearchItem, 0, len(batch))
	for _, item := range batch { if item.Verified { out = append(out, item) } }
	for _, item := range batch { if !item.Verified { out = append(out, item) } }
	return out
}
