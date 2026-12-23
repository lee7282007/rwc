package timeline

import (
	"fmt"
	"testing"
)

func TestFullResetEmptiesTheIndexAndStartsABuild(t *testing.T) {
	fx := newTLFixture(t)
	fx.addPhoto("p1", fx.local("2025-05-10 12:00"))
	fx.people.byPhoto = map[string][]string{"p1": {"person-a"}}
	fx.refresh(false)
	if err := fx.idx.SetMeta(MetaReconciledAt, "1"); err != nil {
		t.Fatal(err)
	}
	if fx.count(`SELECT count(*) FROM days`) == 0 || fx.count(`SELECT count(*) FROM sources`) == 0 {
		t.Fatal("the refresh wrote nothing to reset")
	}
	gen := fx.idx.Gen()
	if err := fx.b.FullReset(ReasonZone); err != nil {
		t.Fatal(err)
	}
	for _, table := range dataTables {
		if n := fx.count(`SELECT count(*) FROM ` + table); n != 0 {
			t.Errorf("%s has %d rows after FullReset", table, n)
		}
	}
	got := fx.dump(`SELECT key, value FROM meta ORDER BY key`)
	want := "home_cell|\nhome_country|\nhome_zone|Asia/Shanghai\nrebuild_reason|zone\nrules_version|" + RulesVersion +
		"\nschema_version|" + SchemaVersion + "\nself_wxid|\nstate|building\nwechat_done_from|\nwechat_media_rows|\nwechat_reparse|"
	if got != want {
		t.Errorf("meta after FullReset:\n%s\nwant:\n%s", got, want)
	}
	if fx.idx.Gen() == gen {
		t.Error("Gen did not move")
	}
}

func TestClearPeopleForgetsWhoIsInEveryPhoto(t *testing.T) {
	fx := newTLFixture(t)
	fx.addPhoto("p1", fx.local("2025-05-10 12:00"))
	fx.addPhoto("p2", fx.local("2025-05-11 12:00"))
	fx.people.byPhoto = map[string][]string{"p1": {"person-a"}, "p2": {"person-a", "person-b"}}
	fx.refresh(false)
	before := fmt.Sprint(fx.count(`SELECT count(*) FROM day_people`), fx.count(`SELECT count(*) FROM moment_people`),
		fx.count(`SELECT count(*) FROM moment_photos WHERE people != ''`))
	if before != "3 3 2" {
		t.Fatalf("people rows before = %s, want 3 3 2", before)
	}
	if err := fx.b.ClearPeople(); err != nil {
		t.Fatal(err)
	}
	after := fmt.Sprint(fx.count(`SELECT count(*) FROM day_people`), fx.count(`SELECT count(*) FROM moment_people`),
		fx.count(`SELECT count(*) FROM moment_photos WHERE people != ''`), fx.count(`SELECT count(*) FROM moment_photos`))
	if after != "0 0 0 2" {
		t.Errorf("people rows after = %s, want 0 0 0 2 (the photos stay in their moments)", after)
	}
}
