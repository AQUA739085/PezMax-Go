package bookmark

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func int64Pointer(value int64) *int64 {
	return &value
}

func TestBookmarkWhereBusinessFilters(t *testing.T) {
	filter := BookmarkFilter{
		Status:          int64Pointer(0),
		DelFlag:         int64Pointer(0),
		CreateTimeStart: "2026-01-01 00:00:00",
		CreateTimeEnd:   "2026-02-01 00:00:00",
	}
	where, args := bookmarkWhere(filter)
	for _, fragment := range []string{"status = ?", "del_flag = ?", "create_time >= ?", "create_time < ?"} {
		if !strings.Contains(where, fragment) {
			t.Fatalf("where missing %q: %s", fragment, where)
		}
	}
	want := []interface{}{int64(0), int64(0), "2026-01-01 00:00:00", "2026-02-01 00:00:00"}
	if len(args) != len(want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
	for index := range want {
		if args[index] != want[index] {
			t.Fatalf("args[%d] = %#v, want %#v", index, args[index], want[index])
		}
	}
}

func TestBookmarkWhereEmptyOmitsNumericFilters(t *testing.T) {
	where, args := bookmarkWhere(BookmarkFilter{})
	if where != "" {
		t.Fatalf("where = %q, want empty", where)
	}
	if len(args) != 0 {
		t.Fatalf("args = %#v, want empty", args)
	}
}

func TestBookmarkDayRangeInclusiveEnd(t *testing.T) {
	start, end, err := bookmarkDayRange("2026-01-01", "2026-01-31")
	if err != nil {
		t.Fatal(err)
	}
	if start != "2026-01-01 00:00:00" {
		t.Fatalf("start = %q", start)
	}
	if end != "2026-02-01 00:00:00" {
		t.Fatalf("end = %q, want next day left-open boundary", end)
	}
}

func TestBookmarkDayRangeRejectsInvalidAndReversed(t *testing.T) {
	if _, _, err := bookmarkDayRange("2026/01/01", ""); err == nil {
		t.Fatal("expected invalid date error")
	}
	if _, _, err := bookmarkDayRange("2026-02-01", "2026-01-01"); err == nil {
		t.Fatal("expected reversed range error")
	}
}

func TestParseBookmarkListFilterKeepsZeroStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = httptest.NewRequest("GET", "/api/bookmarks?status=0&delFlag=0&createTimeStart=2026-01-01&createTimeEnd=2026-01-31&pageSize=999", nil)
	filter, err := parseBookmarkListFilter(context)
	if err != nil {
		t.Fatal(err)
	}
	if filter.Status == nil || *filter.Status != 0 {
		t.Fatalf("status = %#v, want pointer to 0", filter.Status)
	}
	if filter.DelFlag == nil || *filter.DelFlag != 0 {
		t.Fatalf("delFlag = %#v, want pointer to 0", filter.DelFlag)
	}
	if filter.CreateTimeStart != "2026-01-01 00:00:00" || filter.CreateTimeEnd != "2026-02-01 00:00:00" {
		t.Fatalf("range = %q .. %q", filter.CreateTimeStart, filter.CreateTimeEnd)
	}
	if filter.PageSize != 100 {
		t.Fatalf("pageSize = %d, want 100", filter.PageSize)
	}
}

func TestParseBookmarkListFilterRejectsBadStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = httptest.NewRequest("GET", "/api/bookmarks?status=abc", nil)
	if _, err := parseBookmarkListFilter(context); err == nil {
		t.Fatal("expected status parse error")
	}
}
