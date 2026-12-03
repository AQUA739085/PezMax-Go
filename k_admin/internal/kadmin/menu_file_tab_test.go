package kadmin

import "testing"

func TestExamFileMenuUsesPathTabKey(t *testing.T) {
	menu := menuItem{
		ID:        52,
		Type:      menuTypeItem,
		Title:     "试卷文件",
		URI:       "/exam-files",
		Component: "/kadmin/generated/file/FileListView",
	}.toVbenMenu(nil)

	value, ok := menu.Meta["fullPathKey"]
	if !ok || value != false {
		t.Fatalf("exam-files fullPathKey = %#v, want false", value)
	}
}
