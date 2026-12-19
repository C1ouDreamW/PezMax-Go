package kadmin

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/modules/datum"
)

func TestDatumRankRowsOmitsCreateTimeForPublicView(t *testing.T) {
	ranks := []datum.UploaderRank{{
		UserID: 1, UserName: "alice", Avatar: "a.png", Uploads: 3,
		CreateTime: "2026-01-02 03:04:05",
	}}
	rows := datumRankRows(ranks, false)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if _, exists := rows[0]["createTime"]; exists {
		t.Fatal("public rank must not contain createTime")
	}
	encoded, err := json.Marshal(rows)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(encoded), "createTime") {
		t.Fatalf("public payload leaked createTime: %s", encoded)
	}
}

func TestDatumRankRowsIncludesCreateTimeForAuthorizedView(t *testing.T) {
	ranks := []datum.UploaderRank{{
		UserID: 2, UserName: "bob", Avatar: "b.png", Uploads: 7,
		CreateTime: "2026-02-03 04:05:06",
	}}
	rows := datumRankRows(ranks, true)
	if got := rows[0]["createTime"]; got != "2026-02-03 04:05:06" {
		t.Fatalf("createTime = %v", got)
	}
}

func TestDatumRankRowsKeepsLegacyFields(t *testing.T) {
	ranks := []datum.UploaderRank{{UserID: 3, UserName: "carol", Uploads: 5}}
	rows := datumRankRows(ranks, false)
	for _, key := range []string{"userId", "userName", "avatar", "count", "uploads"} {
		if _, exists := rows[0][key]; !exists {
			t.Fatalf("missing legacy field %q", key)
		}
	}
}
