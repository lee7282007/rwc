package faces

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// pfAnchors is the anchor labels for person pid.
func pfAnchors(labels []personal.PeopleLabel, pid string) []personal.PeopleLabel {
	var out []personal.PeopleLabel
	for _, l := range labels {
		if l.Source == personal.SourceAnchor && l.PersonID == pid {
			out = append(out, l)
		}
	}
	return out
}

func TestNamingAGroupMakesAPersonWithAnchors(t *testing.T) {
	fx := newPeopleFixture(t)
	g := fx.group(t, 'A')
	exemplars := fx.exemplarsOf(t, 'A')
	res, err := fx.svc.Update(pfOwner, fx.key(t, 'A'), Update{Name: pfPtr(" 张伟 "), Aliases: &[]string{" 伟哥 ", "", "伟哥", "老张"}})
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimPrefix(res.Key, "p-")
	p, ok := fx.person(t, pid)
	if !ok || p.Name != "张伟" || !reflect.DeepEqual(p.Aliases, []string{"伟哥", "老张"}) || p.Hidden || p.IsMe {
		t.Fatalf("person = %+v (%v)", p, ok)
	}
	if res.Summary != "起名：张伟；改称呼：张伟" || res.Label != "张伟" {
		t.Fatalf("result = %+v", res)
	}
	if op := fx.lastOp(t); op.Kind != "name" || op.Summary != res.Summary {
		t.Fatalf("op = %+v", op)
	}
	// Anchors: the cluster's exemplars (≤ 12), each with the face's stored box.
	anchors := pfAnchors(fx.labels(t), pid)
	if len(anchors) != min(12, len(exemplars)) || len(anchors) == 0 {
		t.Fatalf("anchors = %d, exemplars %d", len(anchors), len(exemplars))
	}
	stored := map[string]grouping.Box{}
	for _, f := range fx.view(t).faces {
		stored[f.PhotoID+"/"+pfItoa(f.FaceID)] = f.Box
	}
	for i, l := range anchors {
		id := exemplars[i]
		f := fx.view(t).faces[id]
		if l.Verdict != personal.LabelIs || l.PhotoID != f.PhotoID || (grouping.Box{X: l.X, Y: l.Y, W: l.W, H: l.H}) != f.Box {
			t.Errorf("anchor %d = %+v, want exemplar %d's box %+v", i, l, id, f.Box)
		}
	}
	// Re-mapped at once: every face of A carries the person, and the group resolves to it.
	faces, groups := fx.rawIdents(t)
	for i := range fx.photos['a'] {
		if id := fx.face(t, 'a', i, 'A'); faces[id] != res.Key {
			t.Errorf("A's face %d carries %q, want %s", id, faces[id], res.Key)
		}
	}
	if groups[g] != pid {
		t.Errorf("group %d's person = %q", g, groups[g])
	}
	if r, err := fx.svc.Resolve(pfOwner, "#"+pfItoa(g)); err != nil || r.Key != res.Key || r.Label != "张伟" {
		t.Errorf("#%d = %+v, %v", g, r, err)
	}

	// A rename writes no more anchors: every exemplar already has one.
	res, err = fx.svc.Update(pfOwner, res.Key, Update{Name: pfPtr("张大伟")})
	if err != nil || res.Summary != "改名：张伟 → 张大伟" {
		t.Fatalf("rename = %+v, %v", res, err)
	}
	if n := len(pfAnchors(fx.labels(t), pid)); n != len(anchors) {
		t.Fatalf("anchors after rename = %d, want %d", n, len(anchors))
	}
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：改名：张伟 → 张大伟" {
		t.Fatalf("undo = %q, %v", msg, err)
	}
	if p, _ := fx.person(t, pid); p.Name != "张伟" {
		t.Fatalf("name after undo = %q", p.Name)
	}
}

func TestUpdateValidatesBeforeWriting(t *testing.T) {
	fx := newPeopleFixture(t)
	a := fx.key(t, 'A')
	before := fx.lastOp(t)
	long := strings.Repeat("长", 41)
	for _, c := range []struct {
		u    Update
		want error
	}{
		{Update{Name: pfPtr("   ")}, ErrBadName},
		{Update{Name: &long}, ErrBadName},
		{Update{}, ErrBadName},
		{Update{Aliases: &[]string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}}, ErrBadAliases},
		{Update{Aliases: &[]string{strings.Repeat("称", 21)}}, ErrBadAliases},
	} {
		if _, err := fx.svc.Update(pfOwner, a, c.u); !errors.Is(err, c.want) {
			t.Errorf("Update(%+v) = %v, want %v", c.u, err, c.want)
		}
	}
	if _, err := fx.svc.Update(pfOwner, "g-9999", Update{Name: pfPtr("张伟")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown key: %v", err)
	}
	if fx.lastOp(t) != before {
		t.Fatal("a refused update wrote an op")
	}
	// 40 characters and 8 称呼 of 20 are fine.
	ok := strings.Repeat("长", 40)
	if _, err := fx.svc.Update(pfOwner, a, Update{Name: &ok, Aliases: &[]string{strings.Repeat("称", 20), "2", "3", "4", "5", "6", "7", "8"}}); err != nil {
		t.Fatalf("limits: %v", err)
	}
}

func TestNamingAGroupWhoseBestFaceTouchesTheFrameEdge(t *testing.T) {
	fx := newPeopleFixture(t)
	edge := fx.face(t, 'b', 0, 'B')
	if !slices.Contains(fx.exemplarsOf(t, 'B'), edge) {
		t.Fatalf("fixture: B's edge face %d is not an exemplar (%v)", edge, fx.exemplarsOf(t, 'B'))
	}
	if box := fx.view(t).faces[edge].Box; box.X != 0 || box.W < 0.0799 || box.W > 0.0801 {
		t.Fatalf("fixture: edge face stored at %+v, want x 0, w 0.08", box)
	}
	res, err := fx.svc.Update(pfOwner, fx.key(t, 'B'), Update{Name: pfPtr("王秀兰")})
	if err != nil {
		t.Fatalf("naming B: %v", err)
	}
	found := false
	for _, l := range pfAnchors(fx.labels(t), strings.TrimPrefix(res.Key, "p-")) {
		found = found || (l.PhotoID == fx.edge && l.X == 0)
	}
	if !found {
		t.Fatal("no anchor on the edge face")
	}
}

func TestUndoingAFirstNameBringsTheUnnamedGroupBack(t *testing.T) {
	fx := newPeopleFixture(t)
	g := pfItoa(fx.group(t, 'B'))
	res, err := fx.svc.Update(pfOwner, "g-"+g, Update{Name: pfPtr("王秀兰")})
	if err != nil {
		t.Fatal(err)
	}
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：起名：王秀兰" {
		t.Fatalf("undo = %q, %v", msg, err)
	}
	if _, ok := fx.person(t, strings.TrimPrefix(res.Key, "p-")); ok {
		t.Fatal("the person made by naming is still there")
	}
	faces, groups := fx.rawIdents(t)
	for id, ident := range faces {
		if ident == res.Key {
			t.Fatalf("face %d still carries %s", id, ident)
		}
	}
	for n, pid := range groups {
		if "p-"+pid == res.Key {
			t.Fatalf("group %d still names %s", n, res.Key)
		}
	}
	if r, err := fx.svc.Resolve(pfOwner, "#"+g); err != nil || r.Key != "g-"+g || r.Label != "未命名 #"+g {
		t.Fatalf("#%s = %+v, %v", g, r, err)
	}
}

func TestHideAndMeAndTheirUndo(t *testing.T) {
	fx := newPeopleFixture(t)
	gB, gF := pfItoa(fx.group(t, 'B')), pfItoa(fx.group(t, 'F'))
	res, err := fx.svc.Update(pfOwner, fx.key(t, 'B'), Update{Hidden: pfPtr(true)})
	if err != nil || res.Summary != "隐藏：未命名 #"+gB || fx.lastOp(t).Kind != "hide" {
		t.Fatalf("hide = %+v, %v (op %+v)", res, err, fx.lastOp(t))
	}
	o, _ := fx.svc.Overview(pfOwner)
	if len(o.Hidden) != 2 || len(o.People) != 2 {
		t.Fatalf("after hiding B: %d hidden, %d shown", len(o.Hidden), len(o.People))
	}
	if res, err = fx.svc.Update(pfOwner, res.Key, Update{Hidden: pfPtr(false)}); err != nil || res.Summary != "取消隐藏：未命名 #"+gB || fx.lastOp(t).Kind != "unhide" {
		t.Fatalf("unhide = %+v, %v", res, err)
	}
	b := res.Key
	// 撤销 twice: B is hidden again, then no person at all.
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：取消隐藏：未命名 #"+gB {
		t.Fatalf("undo unhide = %q, %v", msg, err)
	}
	if p, _ := fx.person(t, strings.TrimPrefix(b, "p-")); !p.Hidden {
		t.Fatal("undoing 取消隐藏 left B shown")
	}
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：隐藏：未命名 #"+gB {
		t.Fatalf("undo hide = %q, %v", msg, err)
	}
	if _, ok := fx.person(t, strings.TrimPrefix(b, "p-")); ok {
		t.Fatal("undoing 隐藏 left the person it made")
	}
	fx.recluster(t) // the run the undo asks for: B's pinned faces are back in the group
	if b = fx.key(t, 'B'); b != "g-"+gB {
		t.Fatalf("B after the undos = %s, want g-%s", b, gB)
	}

	// Me: set, moved to someone else, then cleared on a merged pair.
	if res, err = fx.svc.Update(pfOwner, b, Update{Name: pfPtr("王秀兰"), IsMe: pfPtr(true)}); err != nil || res.Summary != "起名：王秀兰；设为我：王秀兰" || res.Label != "王秀兰" {
		t.Fatalf("name+me = %+v, %v", res, err)
	}
	b = res.Key
	a, err := fx.svc.Update(pfOwner, fx.key(t, 'A'), Update{IsMe: pfPtr(true)})
	if err != nil || a.Label != "我" {
		t.Fatal(err, a)
	}
	if p, _ := fx.person(t, strings.TrimPrefix(b, "p-")); p.IsMe {
		t.Fatal("two people are me")
	}
	if _, err := fx.svc.Undo(pfOwner); err != nil {
		t.Fatal(err)
	}
	if p, _ := fx.person(t, strings.TrimPrefix(b, "p-")); !p.IsMe {
		t.Fatal("undo did not give me back to B")
	}
	merged, err := fx.svc.Merge(pfOwner, b, fx.key(t, 'F'))
	if err != nil || merged.Summary != "合并：王秀兰 → 未命名 #"+gF || fx.lastOp(t).Kind != "merge" {
		t.Fatalf("merge = %+v, %v", merged, err)
	}
	if d, _ := fx.svc.Detail(pfOwner, merged.Key); !d.IsMe || d.Name != "王秀兰" {
		t.Fatalf("merged card = %+v; me and name fold in", d.PersonCardJSON)
	}
	if res, err = fx.svc.Update(pfOwner, merged.Key, Update{IsMe: pfPtr(false)}); err != nil || res.Summary != "取消“我”：王秀兰" || fx.lastOp(t).Kind != "unme" {
		t.Fatalf("clear me = %+v, %v", res, err)
	}
	if p, _ := fx.person(t, strings.TrimPrefix(b, "p-")); p.IsMe {
		t.Fatal("clearing me on the merged person left the member me")
	}
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：取消“我”：王秀兰" {
		t.Fatalf("undo = %q, %v", msg, err)
	}
	if p, _ := fx.person(t, strings.TrimPrefix(b, "p-")); !p.IsMe {
		t.Fatal("undoing 取消“我” did not give me back to B")
	}
	if d, _ := fx.svc.Detail(pfOwner, merged.Key); !d.IsMe {
		t.Fatalf("merged card after the undo = %+v", d.PersonCardJSON)
	}
	// 撤销 of the merge: B is its own person again, and F's group no person.
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：合并：王秀兰 → 未命名 #"+gF {
		t.Fatalf("undo merge = %q, %v", msg, err)
	}
	if p, _ := fx.person(t, strings.TrimPrefix(b, "p-")); p.MergedInto != "" {
		t.Fatalf("B after undoing the merge = %+v", p)
	}
	if _, ok := fx.person(t, strings.TrimPrefix(merged.Key, "p-")); ok {
		t.Fatal("undoing the merge left the person it made of F's group")
	}
	if d, _ := fx.svc.Detail(pfOwner, b); d.Key != b || !d.IsMe || d.Name != "王秀兰" {
		t.Fatalf("B after undoing the merge = %+v", d.PersonCardJSON)
	}
}

func TestMergeFoldsANamedPersonIntoAnUnnamedGroup(t *testing.T) {
	fx := newPeopleFixture(t)
	gF := pfItoa(fx.group(t, 'F'))
	named, err := fx.svc.Update(pfOwner, fx.key(t, 'A'), Update{Name: pfPtr("王秀兰"), Aliases: &[]string{"妈妈"}})
	if err != nil {
		t.Fatal(err)
	}
	labelsBefore := len(fx.labels(t))
	merged, err := fx.svc.Merge(pfOwner, named.Key, "g-"+gF)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Summary != "合并：王秀兰 → 未命名 #"+gF || merged.Label != "王秀兰" || merged.Key == named.Key || fx.lastOp(t).Kind != "merge" {
		t.Fatalf("merge = %+v", merged)
	}
	target := strings.TrimPrefix(merged.Key, "p-")
	if p, _ := fx.person(t, strings.TrimPrefix(named.Key, "p-")); p.MergedInto != target || p.Name != "王秀兰" {
		t.Fatalf("merged row = %+v; nothing is copied, only merged_into is set", p)
	}
	if len(pfAnchors(fx.labels(t), target)) == 0 || len(fx.labels(t)) <= labelsBefore {
		t.Fatal("no anchors for the group merged into")
	}
	d, err := fx.svc.Detail(pfOwner, merged.Key)
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "王秀兰" || !reflect.DeepEqual(d.Aliases, []string{"妈妈"}) || d.PhotoCount != 24 || len(d.MergedFrom) != 1 || d.MergedFrom[0].Key != named.Key {
		t.Fatalf("detail = %+v merged_from %+v", d.PersonCardJSON, d.MergedFrom)
	}
	for _, q := range []string{"妈妈", "王秀兰", named.Key} {
		if r, err := fx.svc.Resolve(pfOwner, q); err != nil || r.Key != merged.Key {
			t.Fatalf("%q = %+v, %v; want %s", q, r, err, merged.Key)
		}
	}

	// 称呼 edited on the merged person replace the members' own in the same op.
	res, err := fx.svc.Update(pfOwner, merged.Key, Update{Aliases: &[]string{"老妈"}})
	if err != nil || res.Summary != "改称呼：王秀兰" || fx.lastOp(t).Kind != "aliases" {
		t.Fatalf("aliases = %+v, %v (op %+v)", res, err, fx.lastOp(t))
	}
	if d, _ = fx.svc.Detail(pfOwner, merged.Key); !reflect.DeepEqual(d.Aliases, []string{"老妈"}) {
		t.Fatalf("aliases = %v, want [老妈]", d.Aliases)
	}
	if p, _ := fx.person(t, strings.TrimPrefix(named.Key, "p-")); len(p.Aliases) != 0 {
		t.Fatalf("member keeps %v", p.Aliases)
	}
	if _, err := fx.svc.Resolve(pfOwner, "妈妈"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("妈妈 after the edit: %v", err)
	}
	// One undo restores both rows.
	if _, err := fx.svc.Undo(pfOwner); err != nil {
		t.Fatal(err)
	}
	if d, _ = fx.svc.Detail(pfOwner, merged.Key); !reflect.DeepEqual(d.Aliases, []string{"妈妈"}) {
		t.Fatalf("after undo aliases = %v", d.Aliases)
	}

	// 分开 gives A back its name, 称呼 and faces.
	res, err = fx.svc.Unmerge(pfOwner, merged.Key, named.Key)
	if err != nil || res.Key != named.Key || res.Summary != "分开：王秀兰" || fx.lastOp(t).Kind != "unmerge" {
		t.Fatalf("unmerge = %+v, %v", res, err)
	}
	// 撤销 of 分开 merges them again; 分开 once more for the rest of the test.
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：分开：王秀兰" {
		t.Fatalf("undo = %q, %v", msg, err)
	}
	if p, _ := fx.person(t, strings.TrimPrefix(named.Key, "p-")); p.MergedInto != target {
		t.Fatalf("after undoing 分开: %+v", p)
	}
	if d, _ = fx.svc.Detail(pfOwner, named.Key); d.Key != merged.Key {
		t.Fatalf("A's key opens %s after undoing 分开, want %s", d.Key, merged.Key)
	}
	if _, err = fx.svc.Unmerge(pfOwner, merged.Key, named.Key); err != nil {
		t.Fatal(err)
	}
	if d, _ = fx.svc.Detail(pfOwner, named.Key); d.Name != "王秀兰" || !reflect.DeepEqual(d.Aliases, []string{"妈妈"}) || d.PhotoCount == 0 {
		t.Fatalf("A after 分开 = %+v", d.PersonCardJSON)
	}
	// The re-cluster the change schedules (labels, 60 s later) gives A back every face.
	fx.recluster(t)
	if d, _ = fx.svc.Detail(pfOwner, named.Key); d.PhotoCount != 16 {
		t.Fatalf("A after the re-cluster has %d photos", d.PhotoCount)
	}
	if d, _ = fx.svc.Detail(pfOwner, merged.Key); d.Named || d.Name != "" || len(d.MergedFrom) != 0 {
		t.Fatalf("F after 分开 = %+v", d.PersonCardJSON)
	}
	if r, err := fx.svc.Resolve(pfOwner, "#"+gF); err != nil || r.Key != merged.Key || r.Label != "未命名 #"+gF {
		t.Fatalf("F as an unnamed person = %+v, %v", r, err)
	}

	if _, err := fx.svc.Merge(pfOwner, named.Key, named.Key); !errors.Is(err, ErrSamePerson) {
		t.Errorf("merge into itself: %v", err)
	}
	if _, err := fx.svc.Merge(pfOwner, named.Key, "g-9999"); !errors.Is(err, ErrNotFound) {
		t.Errorf("merge into nobody: %v", err)
	}
	for _, from := range []string{merged.Key, named.Key, fx.key(t, 'B'), "g-" + gF, "p-00000000-0000-4000-8000-000000000000"} {
		if _, err := fx.svc.Unmerge(pfOwner, merged.Key, from); !errors.Is(err, ErrNotMerged) {
			t.Errorf("Unmerge(%s) = %v, want ErrNotMerged", from, err)
		}
	}
}

func TestRemovingAFaceFromAGroupMakesAnUnnamedPerson(t *testing.T) {
	fx := newPeopleFixture(t)
	g := pfItoa(fx.group(t, 'A'))
	gone := fx.face(t, 'a', 9, 'A')
	box := fx.view(t).faces[gone].Box
	// The face id is stale (re-detected): the box finds it.
	ref := FaceRef{FaceID: 999999, PhotoID: fx.photos['a'][9], Box: [4]float64{box.X + 0.01, box.Y, box.W, box.H}}
	res, err := fx.svc.RemoveFaces(pfOwner, "g-"+g, []FaceRef{ref, ref})
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary != "移出 1 张脸：未命名 #"+g || fx.lastOp(t).Kind != "remove" || !strings.HasPrefix(res.Key, "p-") {
		t.Fatalf("remove = %+v", res)
	}
	pid := strings.TrimPrefix(res.Key, "p-")
	var isNot []personal.PeopleLabel
	for _, l := range fx.labels(t) {
		if l.Verdict == personal.LabelIsNot {
			isNot = append(isNot, l)
		}
	}
	if len(isNot) != 1 || isNot[0].PersonID != pid || isNot[0].Source != personal.SourceUser || isNot[0].PhotoID != ref.PhotoID ||
		(grouping.Box{X: isNot[0].X, Y: isNot[0].Y, W: isNot[0].W, H: isNot[0].H}) != box {
		t.Fatalf("is_not labels = %+v; want one on the stored box %+v", isNot, box)
	}
	for _, l := range pfAnchors(fx.labels(t), pid) {
		if l.PhotoID == ref.PhotoID {
			t.Fatal("the removed face got an anchor")
		}
	}
	if faces, _ := fx.rawIdents(t); faces[gone] != "" {
		t.Fatalf("removed face carries %q", faces[gone])
	}
	// The group is now an unnamed person, still called by its number.
	list, err := fx.svc.ListPeople(pfOwner, true)
	if err != nil || len(list) != 1 || list[0].Key != res.Key || list[0].Group != fx.group(t, 'A') || list[0].Label() != "未命名 #"+g || list[0].Photos != 15 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if r, err := fx.svc.Resolve(pfOwner, "#"+g); err != nil || r.Key != res.Key {
		t.Fatalf("#%s = %+v, %v", g, r, err)
	}
	if names, _ := fx.svc.NamesIn(pfOwner, []string{fx.photos['a'][3], ref.PhotoID}); !reflect.DeepEqual(names, map[string][]string{fx.photos['a'][3]: {"未命名 #" + g}}) {
		t.Fatalf("NamesIn = %v", names)
	}
	// Faces that are not this person's are refused.
	bFace := fx.face(t, 'b', 1, 'B')
	if _, err := fx.svc.RemoveFaces(pfOwner, res.Key, []FaceRef{{FaceID: bFace, PhotoID: fx.photos['b'][1]}}); !errors.Is(err, ErrNoFaces) {
		t.Fatalf("someone else's face: %v", err)
	}

	// 撤销 deletes the is_not label and the person; the re-cluster it asks
	// for puts the face back in the group.
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：移出 1 张脸：未命名 #"+g {
		t.Fatalf("undo = %q, %v", msg, err)
	}
	for _, l := range fx.labels(t) {
		if l.Verdict == personal.LabelIsNot || l.PersonID == pid {
			t.Fatalf("undo left %+v", l)
		}
	}
	if _, ok := fx.person(t, pid); ok {
		t.Fatal("undo left the person")
	}
	fx.recluster(t)
	if faces, _ := fx.rawIdents(t); faces[gone] != "g-"+g {
		t.Fatalf("the face is back as %q, want g-%s", faces[gone], g)
	}
	if list, _ := fx.svc.ListPeople(pfOwner, true); len(list) != 1 || list[0].Key != "g-"+g || list[0].Photos != 16 {
		t.Fatalf("after the undo = %+v", list)
	}
}

func TestSplitMovesFacesToANewPerson(t *testing.T) {
	fx := newPeopleFixture(t)
	named, err := fx.svc.Update(pfOwner, fx.key(t, 'A'), Update{Name: pfPtr("张伟")})
	if err != nil {
		t.Fatal(err)
	}
	var refs []FaceRef
	for _, n := range []int{4, 5} {
		id := fx.face(t, 'a', n, 'A')
		refs = append(refs, faceRef(fx.view(t).faces[id]))
	}
	res, err := fx.svc.SplitFaces(pfOwner, named.Key, refs)
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary != "移到新人物：2 张脸" || fx.lastOp(t).Kind != "split" || res.Key == named.Key {
		t.Fatalf("split = %+v", res)
	}
	nid, aid := strings.TrimPrefix(res.Key, "p-"), strings.TrimPrefix(named.Key, "p-")
	got := map[string]int{}
	for _, l := range fx.labels(t) {
		if l.Source == personal.SourceUser {
			got[l.Verdict+" "+l.PersonID]++
		}
	}
	if !reflect.DeepEqual(got, map[string]int{"is " + nid: 2, "is_not " + aid: 2}) {
		t.Fatalf("user labels = %v", got)
	}
	split, _ := fx.svc.Detail(pfOwner, res.Key)
	a, _ := fx.svc.Detail(pfOwner, named.Key)
	if split.FaceCount != 2 || a.FaceCount != 14 || split.Named {
		t.Fatalf("after split: new %d faces (named %v), A %d", split.FaceCount, split.Named, a.FaceCount)
	}
	if _, err := fx.svc.Undo(pfOwner); err != nil {
		t.Fatal(err)
	}
	for _, l := range fx.labels(t) {
		if l.Source == personal.SourceUser {
			t.Fatalf("undo left %+v", l)
		}
	}
	if _, ok := fx.person(t, nid); ok {
		t.Fatal("undo left the new person")
	}
	fx.recluster(t)
	if a, _ = fx.svc.Detail(pfOwner, named.Key); a.FaceCount != 16 {
		t.Fatalf("after undo and a re-cluster A has %d faces", a.FaceCount)
	}
	if _, err := fx.svc.SplitFaces(pfOwner, named.Key, nil); !errors.Is(err, ErrNoFaces) {
		t.Fatalf("no faces: %v", err)
	}
}

func TestLinkAndUnlinkContacts(t *testing.T) {
	fx := newPeopleFixture(t)
	g := pfItoa(fx.group(t, 'B'))
	contact := personal.ContactItem{Key: "410FE041-5C4E-48DA-B4DE-04C15EA3DBAC:ABPerson", FP: strings.Repeat("ab", 32), DisplayName: "王秀兰",
		Phones: []personal.LabeledValue{{Value: "+86 138 0013 8000", Label: "mobile"}}}
	if _, _, err := fx.users.SaveContacts(pfOwner, pfPhone, []personal.ContactItem{contact}, pfStart); err != nil {
		t.Fatal(err)
	}
	found, _, err := fx.users.SearchContacts(personal.ContactFilter{Owner: pfOwner, Query: "王秀兰"})
	if err != nil || len(found) != 1 {
		t.Fatalf("contact = %v, %v", found, err)
	}
	ct := pfItoa(found[0].ID)
	if err := fx.wc.UpsertContacts([]wechat.Contact{{WxID: "wxid_k3l9m2p8q1", Remark: "妈", Nick: "秀兰"}, {WxID: "20761385942@chatroom", Nick: "相亲相爱一家人", IsGroup: true}}); err != nil {
		t.Fatal(err)
	}

	res, err := fx.svc.Link(pfOwner, "g-"+g, LinkRef{Kind: personal.LinkPhoneContact, Ref: " 0" + ct})
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary != "对上联系人：未命名 #"+g+" ↔ 王秀兰" || res.Label != "王秀兰" || fx.lastOp(t).Kind != "link" {
		t.Fatalf("link = %+v", res)
	}
	if len(pfAnchors(fx.labels(t), strings.TrimPrefix(res.Key, "p-"))) == 0 {
		t.Fatal("linking an unnamed group wrote no anchors")
	}
	if res, err = fx.svc.Link(pfOwner, res.Key, LinkRef{Kind: personal.LinkWechat, Ref: "wxid_k3l9m2p8q1"}); err != nil || res.Label != "妈" {
		t.Fatalf("wechat link = %+v, %v", res, err)
	}
	d, _ := fx.svc.Detail(pfOwner, res.Key)
	want := []LinkJSON{{Kind: "phone_contact", Ref: ct, Name: "王秀兰", Subtitle: "+86 138 0013 8000"}, {Kind: "wechat", Ref: "wxid_k3l9m2p8q1", Name: "妈", Subtitle: "秀兰"}}
	if !reflect.DeepEqual(d.Links, want) {
		t.Fatalf("links = %+v", d.Links)
	}

	for _, c := range []struct {
		l    LinkRef
		want error
	}{
		{LinkRef{Kind: personal.LinkWechat, Ref: "20761385942@chatroom"}, ErrNoContact},
		{LinkRef{Kind: personal.LinkWechat, Ref: "wxid_k3l9m2p8q"}, ErrNoContact},
		{LinkRef{Kind: personal.LinkPhoneContact, Ref: "999"}, ErrNoContact},
		{LinkRef{Kind: personal.LinkPhoneContact, Ref: "ct12"}, ErrNoContact},
		{LinkRef{Kind: "email", Ref: "mum@example.com"}, ErrBadLinkKind},
	} {
		if _, err := fx.svc.Link(pfOwner, res.Key, c.l); !errors.Is(err, c.want) {
			t.Errorf("Link(%+v) = %v, want %v", c.l, err, c.want)
		}
	}
	off := NewService(ServiceConfig{Index: fx.idx, Library: fx.db, Files: fx.files, Owner: pfOwner, Info: DefaultInfo, Users: fx.users, Grouper: fx.g})
	if _, err := off.Link(pfOwner, res.Key, LinkRef{Kind: personal.LinkWechat, Ref: "wxid_k3l9m2p8q1"}); !errors.Is(err, ErrNoContact) {
		t.Errorf("WeChat off: %v", err)
	}

	if res, err = fx.svc.Unlink(pfOwner, res.Key, LinkRef{Kind: personal.LinkWechat, Ref: "wxid_k3l9m2p8q1"}); err != nil || res.Summary != "取消对上：未命名 #"+g+" ↔ 妈" || fx.lastOp(t).Kind != "unlink" {
		t.Fatalf("unlink = %+v, %v", res, err)
	}
	if d, _ = fx.svc.Detail(pfOwner, res.Key); !reflect.DeepEqual(d.Links, want[:1]) {
		t.Fatalf("links after unlink = %+v", d.Links)
	}
	// 撤销 puts the WeChat link back; 撤销 again takes it away, 对上 undone.
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：取消对上：未命名 #"+g+" ↔ 妈" {
		t.Fatalf("undo unlink = %q, %v", msg, err)
	}
	if d, _ = fx.svc.Detail(pfOwner, res.Key); !reflect.DeepEqual(d.Links, want) {
		t.Fatalf("links after undoing unlink = %+v", d.Links)
	}
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：对上联系人：未命名 #"+g+" ↔ 妈" {
		t.Fatalf("undo link = %q, %v", msg, err)
	}
	if d, _ = fx.svc.Detail(pfOwner, res.Key); !reflect.DeepEqual(d.Links, want[:1]) {
		t.Fatalf("links after undoing link = %+v", d.Links)
	}
	if _, err := fx.svc.Unlink(pfOwner, res.Key, LinkRef{Kind: personal.LinkWechat, Ref: "wxid_k3l9m2p8q1"}); !errors.Is(err, ErrNoContact) {
		t.Fatalf("unlink twice: %v", err)
	}

	// A link held by a merged member shows on the person merged into, and Unlink removes it there.
	hidden := fx.key(t, 'D')
	fx.apply(t, personal.PeopleChange{Kind: "link", Summary: "对上联系人：李雷 ↔ 妈",
		Link: []personal.PersonLink{{PersonID: pfPersonE, Kind: personal.LinkWechat, Ref: "wxid_k3l9m2p8q1"}}})
	if d, _ = fx.svc.Detail(pfOwner, hidden); len(d.Links) != 1 || d.Links[0].Ref != "wxid_k3l9m2p8q1" {
		t.Fatalf("folded links = %+v", d.Links)
	}
	if _, err := fx.svc.Unlink(pfOwner, hidden, LinkRef{Kind: personal.LinkWechat, Ref: "wxid_k3l9m2p8q1"}); err != nil {
		t.Fatal(err)
	}
	if links, _ := fx.users.PeopleLinks(pfOwner); len(links) != 1 || links[0].Kind != personal.LinkPhoneContact {
		t.Fatalf("links left = %+v", links)
	}
}

func TestWritesRefuseAnotherAccount(t *testing.T) {
	fx := newPeopleFixture(t)
	a := fx.key(t, 'A')
	before := fx.lastOp(t)
	for name, err := range map[string]error{
		"Update":     func() error { _, err := fx.svc.Update(pfOther, a, Update{Name: pfPtr("张伟")}); return err }(),
		"Rename":     func() error { _, err := fx.svc.Rename(pfOther, a, "张伟"); return err }(),
		"SetAliases": func() error { _, err := fx.svc.SetAliases(pfOther, a, []string{"伟哥"}); return err }(),
		"Merge":      func() error { _, err := fx.svc.Merge(pfOther, a, fx.key(t, 'F')); return err }(),
		"Unmerge": func() error {
			_, err := fx.svc.Unmerge(pfOther, fx.key(t, 'D'), grouping.PersonKey(pfPersonE))
			return err
		}(),
		"Remove": func() error { _, err := fx.svc.RemoveFaces(pfOther, a, nil); return err }(),
		"Split":  func() error { _, err := fx.svc.SplitFaces(pfOther, a, nil); return err }(),
		"Link": func() error {
			_, err := fx.svc.Link(pfOther, a, LinkRef{Kind: "wechat", Ref: "wxid_k3l9m2p8q1"})
			return err
		}(),
		"Unlink": func() error {
			_, err := fx.svc.Unlink(pfOther, a, LinkRef{Kind: "wechat", Ref: "wxid_k3l9m2p8q1"})
			return err
		}(),
		"Undo": func() error { _, err := fx.svc.Undo(pfOther); return err }(),
		"Me":   func() error { return fx.svc.AnswerMePrompt(pfOther, a, false) }(),
	} {
		if !errors.Is(err, ErrOtherAccount) {
			t.Errorf("%s for another account: %v", name, err)
		}
	}
	if fx.lastOp(t) != before {
		t.Fatal("a refused write changed the people data")
	}
}

func TestUndoIsAStack(t *testing.T) {
	fx := newPeopleFixture(t)
	gD := pfItoa(fx.group(t, 'D'))
	d, e := grouping.PersonKey(pfPersonD), grouping.PersonKey(pfPersonE)
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：合并：李雷 → 未命名 #"+gD {
		t.Fatalf("undo = %q, %v", msg, err)
	}
	// E is its own person again, shown, and D is hidden and nameless.
	if got, err := fx.svc.Detail(pfOwner, e); err != nil || got.Key != e || got.Name != "李雷" || got.Hidden {
		t.Fatalf("E after undoing the merge = %+v, %v", got.PersonCardJSON, err)
	}
	if got, err := fx.svc.Detail(pfOwner, d); err != nil || got.Key != d || got.Name != "" || !got.Hidden || len(got.MergedFrom) != 0 {
		t.Fatalf("D after undoing the merge = %+v, %v", got.PersonCardJSON, err)
	}
	// The re-cluster the undo schedules gives each its own photos back.
	fx.recluster(t)
	if got, _ := fx.svc.Detail(pfOwner, e); got.PhotoCount != 5 {
		t.Fatalf("E after the re-cluster has %d photos, want 5", got.PhotoCount)
	}
	if got, _ := fx.svc.Detail(pfOwner, d); got.PhotoCount != 6 {
		t.Fatalf("D after the re-cluster has %d photos, want 6", got.PhotoCount)
	}
	for _, want := range []string{"已撤销：起名：李雷；改称呼：李雷", "已撤销：隐藏：未命名 #" + gD} {
		if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != want {
			t.Fatalf("undo = %q, %v; want %q", msg, err, want)
		}
	}
	if _, err := fx.svc.Undo(pfOwner); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("empty stack: %v", err)
	}
	if people, _ := fx.users.People(pfOwner); len(people) != 0 {
		t.Fatalf("people left = %+v", people)
	}
	if o, _ := fx.svc.Overview(pfOwner); len(o.Hidden) != 0 || o.Undo != nil {
		t.Fatalf("overview after undoing everything: hidden %d, undo %+v", len(o.Hidden), o.Undo)
	}
}

func TestAnsweringTheMePrompt(t *testing.T) {
	fx := newPeopleFixture(t)
	a := fx.key(t, 'A')
	if o, _ := fx.svc.Overview(pfOwner); o.MePrompt == nil || o.MePrompt.Key != a {
		t.Fatalf("me prompt = %+v; want A", o.MePrompt)
	}

	// "No" is remembered (and undoable) without anyone becoming me.
	if err := fx.svc.AnswerMePrompt(pfOwner, a, false); err != nil {
		t.Fatal(err)
	}
	prefs, _ := fx.users.PeoplePrefs(pfOwner)
	if op := fx.lastOp(t); op.Kind != "me_prompt" || op.Summary != "回答“这是你吗？”：不是" || prefs[personal.PrefMePrompt] != "declined" {
		t.Fatalf("op = %+v, prefs %v", op, prefs)
	}
	if o, _ := fx.svc.Overview(pfOwner); o.MePrompt != nil || o.People[0].IsMe {
		t.Fatalf("after no: prompt %+v, A is me %v", o.MePrompt, o.People[0].IsMe)
	}
	if _, err := fx.svc.Undo(pfOwner); err != nil {
		t.Fatal(err)
	}
	if o, _ := fx.svc.Overview(pfOwner); o.MePrompt == nil {
		t.Fatal("undoing the answer did not bring the question back")
	}

	// "Yes" makes A me and records the answer in one change.
	if err := fx.svc.AnswerMePrompt(pfOwner, a, true); err != nil {
		t.Fatal(err)
	}
	if op := fx.lastOp(t); op.Kind != "me" || op.Summary != "设为我：未命名 #"+pfItoa(fx.group(t, 'A')) {
		t.Fatalf("op = %+v", op)
	}
	prefs, _ = fx.users.PeoplePrefs(pfOwner)
	if o, _ := fx.svc.Overview(pfOwner); o.MePrompt != nil || !o.People[0].IsMe || prefs[personal.PrefMePrompt] != "answered" {
		t.Fatalf("after yes: prompt %+v, first card %+v, prefs %v", o.MePrompt, o.People[0], prefs)
	}
	if _, err := fx.svc.Undo(pfOwner); err != nil {
		t.Fatal(err)
	}
	// One undo takes back both the answer and "me".
	prefs, _ = fx.users.PeoplePrefs(pfOwner)
	if v := fx.view(t); v.me != nil || prefs[personal.PrefMePrompt] != "" {
		t.Fatalf("undo of yes: me %v, prefs %v", v.me != nil, prefs)
	}
	if err := fx.svc.AnswerMePrompt(pfOther, a, true); !errors.Is(err, ErrOtherAccount) {
		t.Fatalf("another account: %v", err)
	}
}

func TestRenameAndSetAliasesNeverFindAHiddenPerson(t *testing.T) {
	fx := newPeopleFixture(t)
	before := fx.lastOp(t)
	hidden, e := fx.key(t, 'D'), grouping.PersonKey(pfPersonE)
	gD := pfItoa(fx.group(t, 'D'))
	for _, key := range []string{hidden, e, "g-" + gD} {
		if _, err := fx.svc.Rename(pfOwner, key, "韩梅梅"); !errors.Is(err, ErrNotFound) {
			t.Errorf("Rename(%s) = %v, want ErrNotFound", key, err)
		}
		if _, err := fx.svc.SetAliases(pfOwner, key, []string{"小雷"}); !errors.Is(err, ErrNotFound) {
			t.Errorf("SetAliases(%s) = %v, want ErrNotFound", key, err)
		}
	}
	if fx.lastOp(t) != before {
		t.Fatal("a refused write wrote an op")
	}
	// The desktop's Update still reaches the hidden person.
	if res, err := fx.svc.Update(pfOwner, hidden, Update{Name: pfPtr("韩梅梅")}); err != nil || res.Key != hidden || res.Summary != "改名：李雷 → 韩梅梅" {
		t.Fatalf("Update of the hidden person = %+v, %v", res, err)
	}
	// Rename on a shown person is Update{Name}.
	res, err := fx.svc.Rename(pfOwner, fx.key(t, 'F'), " 张伟 ")
	if err != nil || res.Summary != "起名：张伟" || res.Label != "张伟" || fx.lastOp(t).Kind != "name" {
		t.Fatalf("Rename = %+v, %v", res, err)
	}
	if res, err = fx.svc.SetAliases(pfOwner, res.Key, []string{"伟哥", "伟哥"}); err != nil || res.Summary != "改称呼：张伟" || fx.lastOp(t).Kind != "aliases" {
		t.Fatalf("SetAliases = %+v, %v", res, err)
	}
	if p, _ := fx.person(t, strings.TrimPrefix(res.Key, "p-")); p.Name != "张伟" || !reflect.DeepEqual(p.Aliases, []string{"伟哥"}) {
		t.Fatalf("person = %+v", p)
	}
}

func TestUnmergeTakesBackWhatWasMergedThroughIt(t *testing.T) {
	fx := newPeopleFixture(t)
	gC := pfItoa(fx.group(t, 'C'))
	b, err := fx.svc.Update(pfOwner, fx.key(t, 'B'), Update{Name: pfPtr("王秀兰")})
	if err != nil {
		t.Fatal(err)
	}
	f, err := fx.svc.Update(pfOwner, fx.key(t, 'F'), Update{Name: pfPtr("张伟")})
	if err != nil {
		t.Fatal(err)
	}
	// B, then F, into C's group; then C (with both) into A's.
	c, err := fx.svc.Merge(pfOwner, b.Key, "g-"+gC)
	if err != nil || c.Summary != "合并：王秀兰 → 未命名 #"+gC {
		t.Fatalf("merge B = %+v, %v", c, err)
	}
	if res, err := fx.svc.Merge(pfOwner, f.Key, c.Key); err != nil || res.Key != c.Key || res.Summary != "合并：张伟 → 王秀兰" || res.Label != "张伟" {
		t.Fatalf("merge F = %+v, %v; the newest member names C", res, err)
	}
	a, err := fx.svc.Merge(pfOwner, c.Key, fx.key(t, 'A'))
	if err != nil {
		t.Fatal(err)
	}
	// 分开 C: it takes B and F along, and is named by its newest member, F.
	res, err := fx.svc.Unmerge(pfOwner, a.Key, c.Key)
	if err != nil || res.Key != c.Key || res.Summary != "分开：张伟" || res.Label != "张伟" {
		t.Fatalf("unmerge = %+v, %v", res, err)
	}
	d, err := fx.svc.Detail(pfOwner, c.Key)
	if err != nil || d.Name != "张伟" || !reflect.DeepEqual(d.Aliases, []string{"王秀兰"}) || len(d.MergedFrom) != 2 ||
		d.MergedFrom[0].Key != f.Key || d.MergedFrom[1].Key != b.Key {
		t.Fatalf("C after 分开 = %+v merged_from %+v, %v", d.PersonCardJSON, d.MergedFrom, err)
	}
	if d, _ := fx.svc.Detail(pfOwner, a.Key); d.Name != "" || len(d.MergedFrom) != 0 {
		t.Fatalf("A after 分开 = %+v merged_from %+v", d.PersonCardJSON, d.MergedFrom)
	}
}

func TestMarksSurviveReDetection(t *testing.T) {
	fx := newPeopleFixture(t)
	a, err := fx.svc.Update(pfOwner, fx.key(t, 'A'), Update{Name: pfPtr("张伟"), Aliases: &[]string{"伟哥"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := fx.svc.Update(pfOwner, fx.key(t, 'B'), Update{Hidden: pfPtr(true)})
	if err != nil {
		t.Fatal(err)
	}
	moved := []string{fx.photos['a'][4], fx.photos['a'][13]}
	var refs []FaceRef
	for _, n := range []int{4, 13} {
		refs = append(refs, faceRef(fx.view(t).faces[fx.face(t, 'a', n, 'A')]))
	}
	n, err := fx.svc.SplitFaces(pfOwner, a.Key, refs)
	if err != nil {
		t.Fatal(err)
	}

	// A new engine: every face is found again with a new id and a box moved
	// right by 0.0175 (IoU ≈ 0.70–0.75 with the old one).
	if err := fx.idx.Wipe(); err != nil {
		t.Fatal(err)
	}
	for i := range fx.shots {
		fx.saveFaces(t, &fx.shots[i], 0.0175)
	}
	fx.recluster(t)

	da, err := fx.svc.Detail(pfOwner, a.Key)
	if err != nil || da.Name != "张伟" || !reflect.DeepEqual(da.Aliases, []string{"伟哥"}) || da.PhotoCount != 14 {
		t.Fatalf("A after re-detection = %+v, %v", da.PersonCardJSON, err)
	}
	dn, err := fx.svc.Detail(pfOwner, n.Key)
	if err != nil || dn.FaceCount != 2 {
		t.Fatalf("split person after re-detection = %+v, %v", dn.PersonCardJSON, err)
	}
	var got []string
	for _, f := range dn.Faces {
		got = append(got, f.PhotoID)
	}
	if !reflect.DeepEqual(got, []string{moved[1], moved[0]}) {
		t.Fatalf("split faces in %v, want %v", got, moved)
	}
	db, err := fx.svc.Detail(pfOwner, b.Key)
	if err != nil || !db.Hidden || db.PhotoCount != 8 {
		t.Fatalf("hidden B after re-detection = %+v, %v", db.PersonCardJSON, err)
	}
	people, _ := fx.users.People(pfOwner)
	exists := map[string]bool{}
	for _, p := range people {
		exists[p.ID] = true
	}
	faces, groups := fx.rawIdents(t)
	for id, ident := range faces {
		if pid, ok := strings.CutPrefix(ident, "p-"); ok && !exists[pid] {
			t.Errorf("face %d carries a person that does not exist: %s", id, ident)
		}
	}
	for g, pid := range groups {
		if pid != "" && !exists[pid] {
			t.Errorf("group %d names a person that does not exist", g)
		}
	}
}

func TestAnchorsTopUpToTwelveRoundRobinOverClusters(t *testing.T) {
	// Two clusters of one person with 8 exemplars each: 12 anchors, taken
	// alternately, the bigger cluster first; a face with an is_not label for
	// the person and a face no longer the person's are skipped.
	const pid = "6a1f8d3c-2e7b-4c5a-9d4e-8b3f1a6c2e97"
	photo := func(fid int64) string { return pfPhotoID('h', int(fid)) }
	v := &peopleView{faces: map[int64]*viewFace{}, canon: map[string]string{pid: pid}, params: grouping.ParamsAuraFaceV1}
	id := &identity{key: grouping.PersonKey(pid)}
	small, big := GroupRow{ClusterID: 1, GroupID: 3, Core: 9}, GroupRow{ClusterID: 101, GroupID: 4, Core: 20}
	for i := int64(0); i < 8; i++ {
		for _, c := range []*GroupRow{&small, &big} {
			fid := c.ClusterID + i
			c.Exemplars = append(c.Exemplars, fid)
			key := id.key
			if fid == 103 {
				key = "g-7" // moved away since the last full run
			}
			v.faces[fid] = &viewFace{IdentFace: IdentFace{FaceID: fid, PhotoID: photo(fid), Box: grouping.Box{X: 0.1, Y: 0.1, W: 0.2, H: 0.2}}, key: key}
		}
	}
	id.clusters = []GroupRow{small, big}
	v.fill(id) // orders the clusters: most core faces first
	e := &peopleEdit{v: v, rows: map[string]int{}, made: map[string]string{}, labels: []personal.PeopleLabel{
		{PhotoID: photo(2), X: 0.11, Y: 0.1, W: 0.2, H: 0.2, Verdict: personal.LabelIsNot, PersonID: pid, Source: personal.SourceUser},
		{PhotoID: photo(1), X: 0.1, Y: 0.1, W: 0.2, H: 0.2, Verdict: personal.LabelIs, PersonID: pid, Source: personal.SourceAnchor},
	}}
	e.anchors(id, pid, nil)
	var got []string
	for _, l := range e.change.Labels {
		got = append(got, l.PhotoID)
	}
	// Photo 1 already anchored (counts toward 12, not repeated), 2 is_not, 103 moved.
	var want []string
	for _, fid := range []int64{101, 102, 3, 104, 4, 105, 5, 106, 6, 107, 7} {
		want = append(want, photo(fid))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("anchors = %v\nwant      %v", got, want)
	}
}

func TestWritesAndUndoAskForALabelsRecluster(t *testing.T) {
	fx := newPeopleFixture(t)
	fx.recluster(t) // settles the fixture's own writes
	later := time.Now().Add(2 * time.Minute)
	if why, err := fx.g.Due(later, 1); err != nil || why != "" {
		t.Fatalf("Due after a re-cluster = %q, %v", why, err)
	}
	if _, err := fx.svc.Update(pfOwner, fx.key(t, 'F'), Update{Name: pfPtr("韩梅梅")}); err != nil {
		t.Fatal(err)
	}
	if why, err := fx.g.Due(later, 1); err != nil || why != "labels" {
		t.Fatalf("Due after a write = %q, %v; want labels", why, err)
	}
	fx.recluster(t)
	if _, err := fx.svc.Undo(pfOwner); err != nil {
		t.Fatal(err)
	}
	if why, err := fx.g.Due(later, 1); err != nil || why != "labels" {
		t.Fatalf("Due after an undo = %q, %v; want labels", why, err)
	}
}

// Before the first full grouping no group exists yet, so a write on a group
// key that names nothing is "not ready" (409 not_ready), not "not found".
// Once the index is grouped the same key is not found, and so is an unknown
// person at any time; a named person takes writes before the first grouping.
func TestWritesBeforeTheFirstGroupingAreNotReady(t *testing.T) {
	fx := newPeopleFixture(t)
	a, err := fx.svc.Update(pfOwner, fx.key(t, 'A'), Update{Name: pfPtr("张伟")})
	if err != nil {
		t.Fatal(err)
	}
	group := grouping.GroupKey(9999)
	stranger := grouping.PersonKey("3f8a1c6e-2b9d-4e7a-a5c1-7d0e9b4f2a68")
	if _, err := fx.svc.Update(pfOwner, group, Update{Name: pfPtr("李娜")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a write on an unknown group once grouped: %v; want ErrNotFound", err)
	}

	// The face index is lost: nothing is detected or grouped yet.
	if err := fx.idx.Wipe(); err != nil {
		t.Fatal(err)
	}
	before := fx.lastOp(t)
	for name, err := range map[string]error{
		"Update":     func() error { _, err := fx.svc.Update(pfOwner, group, Update{Name: pfPtr("李娜")}); return err }(),
		"Merge":      func() error { _, err := fx.svc.Merge(pfOwner, group, a.Key); return err }(),
		"Merge into": func() error { _, err := fx.svc.Merge(pfOwner, a.Key, group); return err }(),
		"Remove":     func() error { _, err := fx.svc.RemoveFaces(pfOwner, group, nil); return err }(),
		"Link": func() error {
			_, err := fx.svc.Link(pfOwner, group, LinkRef{Kind: "wechat", Ref: "wxid_k3l9m2p8q1"})
			return err
		}(),
		"Me": func() error { return fx.svc.AnswerMePrompt(pfOwner, group, true) }(),
	} {
		if !errors.Is(err, ErrNotReady) {
			t.Errorf("%s on %s before the first grouping: %v; want ErrNotReady", name, group, err)
		}
	}
	if _, err := fx.svc.Update(pfOwner, stranger, Update{Name: pfPtr("李娜")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("a write on an unknown person before the first grouping: %v; want ErrNotFound", err)
	}
	if fx.lastOp(t) != before {
		t.Fatal("a refused write changed the people data")
	}
	if _, err := fx.svc.Update(pfOwner, a.Key, Update{Aliases: &[]string{"伟哥"}}); err != nil {
		t.Fatalf("a named person before the first grouping: %v", err)
	}
}

// A merged person's faces carry is labels for the member they were named
// under (that member's anchors), and Reattach compares raw person ids
// (§12.11). 移出 must take such a face out of the merged person all the same,
// also once that person is merged on into another; 撤销 puts it back.
func TestRemovingAFaceFromAMergedPersonTakesItOut(t *testing.T) {
	fx := newPeopleFixture(t)
	gF := pfItoa(fx.group(t, 'F'))
	b, err := fx.svc.Update(pfOwner, fx.key(t, 'B'), Update{Name: pfPtr("王秀兰")})
	if err != nil {
		t.Fatal(err)
	}
	merged, err := fx.svc.Merge(pfOwner, b.Key, "g-"+gF)
	if err != nil {
		t.Fatal(err)
	}
	bid, cid := strings.TrimPrefix(b.Key, "p-"), strings.TrimPrefix(merged.Key, "p-")
	// One of B's faces that carries B's own anchor.
	var gone *viewFace
	v := fx.view(t)
	for _, l := range pfAnchors(fx.labels(t), bid) {
		for _, f := range v.byPhoto[l.PhotoID] {
			if gone == nil && f.key == merged.Key && grouping.IoU(f.Box, grouping.Box{X: l.X, Y: l.Y, W: l.W, H: l.H}) >= anchorIoU {
				gone = f
			}
		}
	}
	if gone == nil {
		t.Fatal("no face of the merged person carries B's anchor")
	}
	// in reports whether the face is key's now, and key's face count.
	in := func(key string) (bool, int) {
		t.Helper()
		d, err := fx.svc.Detail(pfOwner, key)
		if err != nil {
			t.Fatal(err)
		}
		return fx.view(t).faces[gone.FaceID].key == key, d.FaceCount
	}
	if has, n := in(merged.Key); !has || n != 16 {
		t.Fatalf("before: face in = %v, %d faces; want true, 16", has, n)
	}

	res, err := fx.svc.RemoveFaces(pfOwner, merged.Key, []FaceRef{faceRef(gone)})
	if err != nil || res.Key != merged.Key || res.Summary != "移出 1 张脸：王秀兰" || fx.lastOp(t).Kind != "remove" {
		t.Fatalf("remove = %+v, %v", res, err)
	}
	if has, n := in(merged.Key); has || n != 15 {
		t.Fatalf("after 移出: face in = %v, %d faces; want false, 15", has, n)
	}
	got := map[string]bool{}
	for _, l := range fx.labels(t) {
		if l.Source != personal.SourceUser {
			continue
		}
		if l.Verdict != personal.LabelIsNot || l.PhotoID != gone.PhotoID || (grouping.Box{X: l.X, Y: l.Y, W: l.W, H: l.H}) != gone.Box {
			t.Fatalf("user label %+v; want is_not labels on the removed face's stored box only", l)
		}
		got[l.PersonID] = true
	}
	if !reflect.DeepEqual(got, map[string]bool{cid: true, bid: true}) {
		t.Fatalf("is_not labels for %v; want the merged person and B, whose anchor is on the face", got)
	}
	// The re-cluster may take unpinned look-alikes along with the face, as it
	// does for a person never merged; the face itself stays out.
	fx.recluster(t)
	if has, _ := in(merged.Key); has {
		t.Fatal("after the re-cluster the face is the merged person's again")
	}

	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销：移出 1 张脸：王秀兰" {
		t.Fatalf("undo = %q, %v", msg, err)
	}
	for _, l := range fx.labels(t) {
		if l.Verdict == personal.LabelIsNot {
			t.Fatalf("undo left %+v", l)
		}
	}
	fx.recluster(t)
	if has, n := in(merged.Key); !has || n != 16 {
		t.Fatalf("after the undo: face in = %v, %d faces; want true, 16", has, n)
	}

	// Merged on into A's group: the face is B's anchor's, two merges down.
	z, err := fx.svc.Merge(pfOwner, merged.Key, fx.key(t, 'A'))
	if err != nil {
		t.Fatal(err)
	}
	has, before := in(z.Key)
	if !has {
		t.Fatal("the face is not the person merged into")
	}
	if _, err := fx.svc.RemoveFaces(pfOwner, z.Key, []FaceRef{faceRef(fx.view(t).faces[gone.FaceID])}); err != nil {
		t.Fatal(err)
	}
	if has, n := in(z.Key); has || n != before-1 {
		t.Fatalf("after 移出 two merges down: face in = %v, %d faces; want false, %d", has, n, before-1)
	}
	fx.recluster(t)
	if has, _ := in(z.Key); has {
		t.Fatal("after its re-cluster the face is the person merged into's again")
	}
}

// Clearing the members' 称呼 or 我 is a side effect, not an edit of them:
// a merged person without a name of its own keeps its newest member's name,
// and the write's label is that name.
func TestClearingMembersKeepsAMergedPersonsName(t *testing.T) {
	// B (王秀兰, 称呼 阿兰, 我), then F (张伟), merged into C's group: C is
	// called 张伟, after F, its newest member.
	setup := func(t *testing.T) (fx *peopleFixture, b, f, c WriteResult, shown func(when string) Detail) {
		fx = newPeopleFixture(t)
		gC := pfItoa(fx.group(t, 'C'))
		b, err := fx.svc.Update(pfOwner, fx.key(t, 'B'), Update{Name: pfPtr("王秀兰"), Aliases: &[]string{"阿兰"}, IsMe: pfPtr(true)})
		if err != nil {
			t.Fatal(err)
		}
		if f, err = fx.svc.Update(pfOwner, fx.key(t, 'F'), Update{Name: pfPtr("张伟")}); err != nil {
			t.Fatal(err)
		}
		if c, err = fx.svc.Merge(pfOwner, b.Key, "g-"+gC); err != nil {
			t.Fatal(err)
		}
		if res, err := fx.svc.Merge(pfOwner, f.Key, c.Key); err != nil || res.Key != c.Key || res.Label != "张伟" {
			t.Fatalf("merge F = %+v, %v", res, err)
		}
		// shown checks C's name and its members' order (F, merged last, first).
		shown = func(when string) Detail {
			t.Helper()
			d, err := fx.svc.Detail(pfOwner, c.Key)
			if err != nil || d.Name != "张伟" || len(d.MergedFrom) != 2 || d.MergedFrom[0].Key != f.Key || d.MergedFrom[1].Key != b.Key {
				t.Fatalf("%s: C = %+v merged_from %+v, %v; want 张伟, F then B", when, d.PersonCardJSON, d.MergedFrom, err)
			}
			return d
		}
		if d := shown("merged"); !d.IsMe || !reflect.DeepEqual(d.Aliases, []string{"王秀兰", "阿兰"}) {
			t.Fatalf("merged: C = %+v", d.PersonCardJSON)
		}
		return fx, b, f, c, shown
	}

	t.Run("称呼", func(t *testing.T) {
		fx, b, _, c, shown := setup(t)
		res, err := fx.svc.SetAliases(pfOwner, c.Key, []string{"老张"})
		if err != nil || res.Key != c.Key || res.Label != "张伟" || res.Summary != "改称呼：张伟" {
			t.Fatalf("SetAliases = %+v, %v", res, err)
		}
		if d := shown("称呼 set"); !reflect.DeepEqual(d.Aliases, []string{"老张", "王秀兰"}) {
			t.Fatalf("称呼 set: aliases = %v, want [老张 王秀兰]", d.Aliases)
		}
		if p, _ := fx.person(t, strings.TrimPrefix(b.Key, "p-")); len(p.Aliases) != 0 {
			t.Fatalf("B keeps %v", p.Aliases)
		}
		if _, err := fx.svc.Undo(pfOwner); err != nil {
			t.Fatal(err)
		}
		if d := shown("undone"); !reflect.DeepEqual(d.Aliases, []string{"王秀兰", "阿兰"}) {
			t.Fatalf("undone: aliases = %v", d.Aliases)
		}
	})

	t.Run("取消我", func(t *testing.T) {
		fx, b, _, c, shown := setup(t)
		res, err := fx.svc.Update(pfOwner, c.Key, Update{IsMe: pfPtr(false)})
		if err != nil || res.Key != c.Key || res.Label != "张伟" || res.Summary != "取消“我”：张伟" {
			t.Fatalf("取消“我” = %+v, %v", res, err)
		}
		if d := shown("我 cleared"); d.IsMe {
			t.Fatalf("我 cleared: C = %+v", d.PersonCardJSON)
		}
		if p, _ := fx.person(t, strings.TrimPrefix(b.Key, "p-")); p.IsMe {
			t.Fatal("B is still 我")
		}
		if _, err := fx.svc.Undo(pfOwner); err != nil {
			t.Fatal(err)
		}
		if d := shown("undone"); !d.IsMe {
			t.Fatalf("undone: C = %+v", d.PersonCardJSON)
		}
	})
}

// pfSameSet reports whether a and b hold the same strings, ignoring order
// and case (strings.EqualFold), each list being free of repeats.
func pfSameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		if !slices.ContainsFunc(b, func(y string) bool { return strings.EqualFold(x, y) }) {
			return false
		}
	}
	return true
}

// The 起名 dialog shows a merged person's folded name and 称呼 (§6.10.3) and
// sends back what it shows. Saving it must leave each member's own name and
// 称呼 with that member, so that 分开 restores each person as it was (D21).
func TestTheNameDialogOnAMergedPersonKeepsWhatEachMemberOwns(t *testing.T) {
	t.Run("named into named, saved unchanged", func(t *testing.T) {
		// Both are called 老师: A keeps its own 老师 too.
		fx := newPeopleFixture(t)
		a, err := fx.svc.Update(pfOwner, fx.key(t, 'A'), Update{Name: pfPtr("张伟"), Aliases: &[]string{"老师"}})
		if err != nil {
			t.Fatal(err)
		}
		b, err := fx.svc.Update(pfOwner, fx.key(t, 'B'), Update{Name: pfPtr("王秀兰"), Aliases: &[]string{"妈妈", "老师"}})
		if err != nil {
			t.Fatal(err)
		}
		if res, err := fx.svc.Merge(pfOwner, b.Key, a.Key); err != nil || res.Key != a.Key {
			t.Fatalf("merge = %+v, %v", res, err)
		}
		d, err := fx.svc.Detail(pfOwner, a.Key)
		if err != nil || d.Name != "张伟" || !reflect.DeepEqual(d.Aliases, []string{"老师", "王秀兰", "妈妈"}) {
			t.Fatalf("merged = %+v, %v", d.PersonCardJSON, err)
		}
		// An older desktop sends both fields back as shown.
		if _, err := fx.svc.Update(pfOwner, a.Key, Update{Name: pfPtr(d.Name), Aliases: pfPtr(d.Aliases)}); err != nil {
			t.Fatalf("saved unchanged: %v", err)
		}
		if d, _ := fx.svc.Detail(pfOwner, a.Key); d.Name != "张伟" || !pfSameSet(d.Aliases, []string{"老师", "王秀兰", "妈妈"}) {
			t.Fatalf("after saving unchanged = %+v", d.PersonCardJSON)
		}
		if _, err := fx.svc.Unmerge(pfOwner, a.Key, b.Key); err != nil {
			t.Fatal(err)
		}
		if p, _ := fx.person(t, strings.TrimPrefix(a.Key, "p-")); p.Name != "张伟" || !reflect.DeepEqual(p.Aliases, []string{"老师"}) {
			t.Fatalf("A after 分开 = %+v; want 张伟 with 老师 only", p)
		}
		if p, _ := fx.person(t, strings.TrimPrefix(b.Key, "p-")); p.Name != "王秀兰" || !reflect.DeepEqual(p.Aliases, []string{"妈妈", "老师"}) {
			t.Fatalf("B after 分开 = %+v; want 王秀兰 with 妈妈 and 老师", p)
		}
		for _, q := range []string{"妈妈", "王秀兰"} {
			if r, err := fx.svc.Resolve(pfOwner, q); err != nil || r.Key != b.Key || len(r.Candidates) != 0 {
				t.Errorf("Resolve(%s) = %+v, %v; want %s alone", q, r, err, b.Key)
			}
		}
	})

	// The Task 11 checklist's item 7: 王秀兰 (妈妈) merged into an unnamed
	// group, 起名 opened only to add 老妈, then 分开. The desktop sends only
	// the 称呼; an older desktop sends the name shown too.
	for _, c := range []struct {
		name     string
		sendName bool
	}{{"称呼 only", false}, {"name and 称呼", true}} {
		t.Run("named into an unnamed group, 称呼 added, "+c.name, func(t *testing.T) {
			fx := newPeopleFixture(t)
			b, err := fx.svc.Update(pfOwner, fx.key(t, 'B'), Update{Name: pfPtr("王秀兰"), Aliases: &[]string{"妈妈"}})
			if err != nil {
				t.Fatal(err)
			}
			merged, err := fx.svc.Merge(pfOwner, b.Key, fx.key(t, 'F'))
			if err != nil {
				t.Fatal(err)
			}
			cid, bid := strings.TrimPrefix(merged.Key, "p-"), strings.TrimPrefix(b.Key, "p-")
			edit := func() {
				t.Helper()
				u := Update{Aliases: &[]string{"妈妈", "老妈"}}
				if c.sendName {
					u.Name = pfPtr("王秀兰")
				}
				if _, err := fx.svc.Update(pfOwner, merged.Key, u); err != nil {
					t.Fatalf("edit: %v", err)
				}
			}
			edit()
			if d, _ := fx.svc.Detail(pfOwner, merged.Key); d.Name != "王秀兰" || !pfSameSet(d.Aliases, []string{"妈妈", "老妈"}) {
				t.Fatalf("after the edit = %+v", d.PersonCardJSON)
			}
			if p, _ := fx.person(t, cid); p.Name != "" || !reflect.DeepEqual(p.Aliases, []string{"老妈"}) {
				t.Fatalf("the group's own row = %+v; want no name and 老妈 only", p)
			}
			if p, _ := fx.person(t, bid); p.Name != "王秀兰" || !reflect.DeepEqual(p.Aliases, []string{"妈妈"}) {
				t.Fatalf("B's own row = %+v", p)
			}
			// One 撤销 takes the edit back whole.
			if _, err := fx.svc.Undo(pfOwner); err != nil {
				t.Fatal(err)
			}
			if d, _ := fx.svc.Detail(pfOwner, merged.Key); d.Name != "王秀兰" || !reflect.DeepEqual(d.Aliases, []string{"妈妈"}) || fx.lastOp(t).Kind != "merge" {
				t.Fatalf("undone = %+v (last op %+v)", d.PersonCardJSON, fx.lastOp(t))
			}
			edit()
			if _, err := fx.svc.Unmerge(pfOwner, merged.Key, b.Key); err != nil {
				t.Fatal(err)
			}
			if p, _ := fx.person(t, cid); p.Name != "" || !reflect.DeepEqual(p.Aliases, []string{"老妈"}) {
				t.Fatalf("the group after 分开 = %+v; want no name and 老妈 only", p)
			}
			if p, _ := fx.person(t, bid); p.Name != "王秀兰" || !reflect.DeepEqual(p.Aliases, []string{"妈妈"}) {
				t.Fatalf("B after 分开 = %+v; want 王秀兰 with 妈妈", p)
			}
			for q, want := range map[string]string{"妈妈": b.Key, "王秀兰": b.Key, "老妈": merged.Key} {
				if r, err := fx.svc.Resolve(pfOwner, q); err != nil || r.Key != want || len(r.Candidates) != 0 {
					t.Errorf("Resolve(%s) = %+v, %v; want %s alone", q, r, err, want)
				}
			}
		})
	}
}

// A merged person's folded 称呼 can hold a member's name of up to 40
// characters and more than 8 entries; the dialog edits that whole list.
// Only the canonical person's own 称呼 are held to 8 of at most 20.
func TestTheNameDialogEditsAMergedPersonsWholeFoldedList(t *testing.T) {
	fx := newPeopleFixture(t)
	long := strings.Repeat("长", 25)
	own := []string{"阿一", "阿二", "阿三", "阿四", "阿五", "阿六", "阿七", "阿八"}
	a, err := fx.svc.Update(pfOwner, fx.key(t, 'A'), Update{Name: pfPtr("张伟"), Aliases: &[]string{"伟哥"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := fx.svc.Update(pfOwner, fx.key(t, 'B'), Update{Name: &long, Aliases: pfPtr(own)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.svc.Merge(pfOwner, b.Key, a.Key); err != nil {
		t.Fatal(err)
	}
	folded := append([]string{"伟哥", long}, own...)
	d, err := fx.svc.Detail(pfOwner, a.Key)
	if err != nil || d.Name != "张伟" || !reflect.DeepEqual(d.Aliases, folded) {
		t.Fatalf("merged = %+v, %v", d.PersonCardJSON, err)
	}
	// Saved as shown: 10 entries, one of 25 characters.
	if _, err := fx.svc.Update(pfOwner, a.Key, Update{Name: pfPtr("张伟"), Aliases: pfPtr(folded)}); err != nil {
		t.Fatalf("saved unchanged: %v", err)
	}
	// A new 称呼 of 21 characters, or a 9th of A's own, is still refused.
	before := fx.lastOp(t)
	fresh := []string{"新一", "新二", "新三", "新四", "新五", "新六", "新七", "新八"}
	for _, list := range [][]string{
		append(slices.Clone(folded), strings.Repeat("称", 21)),
		append(slices.Clone(folded), fresh...), // A's own: 伟哥 and 8 more
	} {
		if _, err := fx.svc.Update(pfOwner, a.Key, Update{Aliases: &list}); !errors.Is(err, ErrBadAliases) {
			t.Errorf("Update(%v) = %v, want ErrBadAliases", list, err)
		}
	}
	if fx.lastOp(t) != before {
		t.Fatal("a refused edit wrote an op")
	}

	// The dialog renames A, drops 伟哥 and 阿八, and adds 老张.
	edited := append(append([]string{long}, own[:7]...), "老张")
	res, err := fx.svc.Update(pfOwner, a.Key, Update{Name: pfPtr("张大伟"), Aliases: &edited})
	if err != nil || res.Summary != "改名：张伟 → 张大伟；改称呼：张大伟" {
		t.Fatalf("edit = %+v, %v", res, err)
	}
	if d, _ := fx.svc.Detail(pfOwner, a.Key); d.Name != "张大伟" || !pfSameSet(d.Aliases, edited) {
		t.Fatalf("after the edit = %+v, want 称呼 %v", d.PersonCardJSON, edited)
	}
	if p, _ := fx.person(t, strings.TrimPrefix(a.Key, "p-")); !reflect.DeepEqual(p.Aliases, []string{"老张"}) {
		t.Fatalf("A's own 称呼 = %v, want [老张]", p.Aliases)
	}
	if p, _ := fx.person(t, strings.TrimPrefix(b.Key, "p-")); p.Name != long || !reflect.DeepEqual(p.Aliases, own[:7]) {
		t.Fatalf("B's own row = %+v", p)
	}
	// One 撤销 restores both rows.
	if msg, err := fx.svc.Undo(pfOwner); err != nil || msg != "已撤销："+res.Summary {
		t.Fatalf("undo = %q, %v", msg, err)
	}
	if d, _ := fx.svc.Detail(pfOwner, a.Key); d.Name != "张伟" || !reflect.DeepEqual(d.Aliases, folded) {
		t.Fatalf("undone = %+v", d.PersonCardJSON)
	}
	if p, _ := fx.person(t, strings.TrimPrefix(b.Key, "p-")); !reflect.DeepEqual(p.Aliases, own) {
		t.Fatalf("B after 撤销 = %+v", p)
	}
}
