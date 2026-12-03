package kadmin

import "testing"

func TestBookmarkMenuUsesPathTabKey(t *testing.T) {
	menu := menuItem{
		ID:        51,
		Type:      menuTypeItem,
		Title:     "书签",
		URI:       "/bookmarks",
		Component: "/kadmin/generated/bookmark/BookmarkListView",
	}.toVbenMenu(nil)

	value, ok := menu.Meta["fullPathKey"]
	if !ok || value != false {
		t.Fatalf("bookmarks fullPathKey = %#v, want false", value)
	}
}
