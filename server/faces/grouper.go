package faces

import (
	"context"
	"log"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/model"
)

// GroupLibrary is what grouping reads from the main database (*database.DB).
type GroupLibrary interface {
	library.Photos
	BurstReps() (map[string]string, error)
}

// PinSource is the user's face marks in grouping's terms (Task 7 adapts personal.Store; nil = no marks).
type PinSource interface {
	// Pins returns owner's labels and canon: every person id of owner → its canonical id
	// (following merged_into). A person absent from canon does not exist (deleted by undo).
	Pins(owner string) (labels []grouping.Label, canon map[string]string, err error)
	// Gen moves whenever Pins may have changed (UsersPins: Users.PeopleGen()).
	Gen() int64
}

// GrouperConfig is what a Grouper works on.
type GrouperConfig struct {
	Index   *Index
	Library GroupLibrary
	Pins    PinSource // nil until Task 7
	Owner   string    // cfg.UserID
	Params  grouping.Params
	Space   string                // ModelAuraFaceV1
	Home    func() *time.Location // exemplar years; nil = UTC
	Workers int                   // max(1, runtime.NumCPU()/2)
	Now     func() time.Time      // nil = time.Now
}

const (
	labelQuiet    = time.Minute    // a "labels" re-cluster waits this long after the last edit
	backfillEvery = 2000           // new embedded faces that force a re-cluster during backfill
	pendingMin    = 50             // pending faces always worth a re-cluster once the backlog is done
	pendingMaxAge = 24 * time.Hour // a pending face this old forces a re-cluster once the backlog is done
)

// face_assign.how values (contract §5.1).
const (
	howCore    = "core"
	howAttach  = "attach"
	howInc     = "inc"
	howPin     = "pin"
	howPending = "pending"
	howNone    = "none"
)

// Grouper keeps faces_index.db's grouping current: full re-clusters, the
// incremental placing of new photos' faces, and the immediate re-map after a
// label change. Every grouping write happens under mu; a re-cluster computes
// without it.
type Grouper struct {
	c GrouperConfig

	mu        sync.Mutex
	stopped   bool
	loaded    bool
	clustered bool
	model     *grouping.Model
	clusters  []grouping.Cluster // the model's clusters, with their sums
	touched   bool
	lastTouch time.Time

	wake   chan struct{} // a Touch wakes Run
	stopCh chan struct{} // closed by Stop

	// beforeWrite (tests only) runs after a re-cluster has computed and
	// before it takes mu to write.
	beforeWrite func()
}

// NewGrouper returns a Grouper; Run (or Load) starts it.
func NewGrouper(c GrouperConfig) *Grouper {
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Home == nil {
		c.Home = func() *time.Location { return time.UTC }
	}
	if c.Workers < 1 {
		c.Workers = 1
	}
	return &Grouper{c: c, wake: make(chan struct{}, 1), stopCh: make(chan struct{})}
}

// groupingFace is f as the algorithms see it, before the library fills in
// the moment, device and time.
func groupingFace(f StoredFace) grouping.Face {
	return grouping.Face{ID: f.FaceID, PhotoID: f.PhotoID, Moment: f.PhotoID, Box: f.Box,
		WidthPx: f.WidthPx, Quality: f.Quality, YawDeg: f.Yaw, PitchDeg: f.Pitch, Vec: f.Vec}
}

// clusterKey is the identity key of a stored group: its person, else its number.
func clusterKey(g GroupRow) string {
	if g.PersonID != "" {
		return grouping.PersonKey(g.PersonID)
	}
	return grouping.GroupKey(g.GroupID)
}

// readPins reads the owner's labels and canon map; no PinSource means none.
func (g *Grouper) readPins() ([]grouping.Label, map[string]string, error) {
	if g.c.Pins == nil {
		return nil, map[string]string{}, nil
	}
	labels, canon, err := g.c.Pins.Pins(g.c.Owner)
	if err != nil {
		return nil, nil, err
	}
	if canon == nil {
		canon = map[string]string{}
	}
	return labels, canon, nil
}

// pinGen is the PinSource's generation, 0 without one.
func (g *Grouper) pinGen() int64 {
	if g.c.Pins == nil {
		return 0
	}
	return g.c.Pins.Gen()
}

// labelledPhotos is the set of photos that carry a label.
func labelledPhotos(labels []grouping.Label) map[string]bool {
	out := make(map[string]bool, len(labels))
	for _, l := range labels {
		out[l.PhotoID] = true
	}
	return out
}

// prevPersonOf maps a stored ident to its canonical person: "" for a group
// key, an empty ident, or a person missing from canon (deleted).
func prevPersonOf(ident string, canon map[string]string) string {
	pid, _, ok := grouping.ParseKey(ident)
	if !ok || pid == "" {
		return ""
	}
	return canon[pid]
}

// setModel makes clusters (with their sums) the incremental model, keyed by keyOf.
func (g *Grouper) setModel(clusters []grouping.Cluster, keyOf map[int64]string) {
	g.clusters = clusters
	g.model = grouping.NewModel(clusters, keyOf, g.c.Params)
}

// Load rebuilds the Model from face_assign, face_groups and the vectors (no run).
func (g *Grouper) Load() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return nil
	}
	return g.loadLocked()
}

// loadLocked is Load under mu. It rebuilds each stored cluster as the last
// full run left it, so a restart scores new faces as the running grouper
// does: faces stored as 'core' are its core members and 'attach' or 'inc'
// faces are attached (contract §5.1). A 'pin' or 'none' face that still has
// the cluster's id (a pinned member, or one 不是 the cluster's person) is a
// member by its tier, core when ClassifyTier says so, as the run counted it
// (§12.12 step 3). An 'inc' face never adds to a sum (§12.7); a 'pending'
// face and a face in no cluster are no member. The core members' vectors
// and photos come back too, so the top-k score and the split siblings (D38)
// are the running grouper's.
func (g *Grouper) loadLocked() error {
	stored, err := g.c.Index.ClusterInput(g.c.Space)
	if err != nil {
		return err
	}
	assigns, err := g.c.Index.Assignments()
	if err != nil {
		return err
	}
	groups, err := g.c.Index.Groups()
	if err != nil {
		return err
	}
	clusteredAt, err := g.c.Index.Meta("clustered_at")
	if err != nil {
		return err
	}
	byID := make(map[int64]StoredFace, len(stored))
	for _, f := range stored {
		byID[f.FaceID] = f
	}
	group := make(map[int64]GroupRow, len(groups))
	for _, gr := range groups {
		group[gr.ClusterID] = gr
	}
	core := make(map[int64][]int64)
	attached := make(map[int64][]int64)
	vecs := make(map[int64][]float32)
	photoOf := make(map[int64]string)
	for _, a := range assigns {
		if _, ok := group[a.ClusterID]; !ok || a.ClusterID == 0 {
			continue
		}
		f, ok := byID[a.FaceID]
		if !ok || f.Vec == nil {
			continue
		}
		switch a.How {
		case howCore:
			core[a.ClusterID] = append(core[a.ClusterID], a.FaceID)
		case howAttach, howInc:
			attached[a.ClusterID] = append(attached[a.ClusterID], a.FaceID)
		case howPin, howNone:
			if grouping.ClassifyTier(groupingFace(f), g.c.Params) == grouping.TierCore {
				core[a.ClusterID] = append(core[a.ClusterID], a.FaceID)
			} else {
				attached[a.ClusterID] = append(attached[a.ClusterID], a.FaceID)
			}
		default:
			continue
		}
		vecs[a.FaceID] = f.Vec
		photoOf[a.FaceID] = f.PhotoID
	}
	clusters := grouping.RebuildClusters(core, attached, vecs, photoOf)
	keyOf := make(map[int64]string, len(clusters))
	for _, c := range clusters {
		keyOf[c.ID] = clusterKey(group[c.ID])
	}
	g.setModel(clusters, keyOf)
	g.loaded = true
	g.clustered = clusteredAt != ""
	return nil
}

// runInput is everything a full run reads (contract §12.12 step 1).
type runInput struct {
	faces      []grouping.Face
	byID       map[int64]grouping.Face
	pins       []grouping.Pin
	prevGroup  map[int64]int64  // face → its group before
	prevPerson map[int64]string // face → canonical person before
	photoOf    map[int64]string
	seq        int64 // meta group_seq, at least 1
}

// readRun reads a full run's input; no lock is held.
func (g *Grouper) readRun() (runInput, error) {
	in := runInput{byID: map[int64]grouping.Face{}, prevGroup: map[int64]int64{},
		prevPerson: map[int64]string{}, photoOf: map[int64]string{}, seq: 1}
	stored, err := g.c.Index.ClusterInput(g.c.Space)
	if err != nil {
		return in, err
	}
	photos, err := g.c.Library.LibraryPhotos()
	if err != nil {
		return in, err
	}
	reps, err := g.c.Library.BurstReps()
	if err != nil {
		return in, err
	}
	labels, canon, err := g.readPins()
	if err != nil {
		return in, err
	}
	assigns, err := g.c.Index.Assignments()
	if err != nil {
		return in, err
	}
	groups, err := g.c.Index.Groups()
	if err != nil {
		return in, err
	}
	seq, err := g.c.Index.Meta("group_seq")
	if err != nil {
		return in, err
	}
	if n, err := strconv.ParseInt(seq, 10, 64); err == nil && n > 0 {
		in.seq = n
	}
	lib := make(map[string]*model.Photo, len(photos))
	for _, p := range photos {
		lib[p.ID] = p
	}
	labelled := labelledPhotos(labels)
	var dets []grouping.Det
	for _, f := range stored {
		p, ok := lib[f.PhotoID]
		if !ok {
			continue
		}
		gf := groupingFace(f)
		if rep := reps[f.PhotoID]; rep != "" {
			gf.Moment = rep
		}
		gf.DeviceID = p.DeviceID
		gf.TakenAt = photoTime(p).Unix()
		in.faces = append(in.faces, gf)
		in.byID[gf.ID] = gf
		in.photoOf[gf.ID] = gf.PhotoID
		if labelled[gf.PhotoID] {
			dets = append(dets, grouping.Det{FaceID: gf.ID, PhotoID: gf.PhotoID, Box: gf.Box})
		}
	}
	in.pins, _ = grouping.Reattach(labels, dets, canon)
	groupOf := make(map[int64]int64, len(groups))
	for _, gr := range groups {
		groupOf[gr.ClusterID] = gr.GroupID
	}
	for _, a := range assigns {
		if _, ok := in.byID[a.FaceID]; !ok {
			continue
		}
		if gid, ok := groupOf[a.ClusterID]; ok && a.ClusterID != 0 {
			in.prevGroup[a.FaceID] = gid
		}
		if p := prevPersonOf(a.Ident, canon); p != "" {
			in.prevPerson[a.FaceID] = p
		}
	}
	return in, nil
}

// buildWrite turns a run into the rows to store and the model's keys
// (contract §12.12 steps 2–3). Exemplars are picked again with home-zone years.
func (g *Grouper) buildWrite(in runInput, res grouping.Result, readAt time.Time) (ClusterWrite, map[int64]string) {
	groupOf, redirects, seq := grouping.MatchGroups(in.prevGroup, res.Clusters, in.seq)
	member := make(map[int64]bool, len(in.faces))
	for _, c := range res.Clusters {
		for _, id := range c.Faces {
			member[id] = true
		}
		for _, id := range c.Attached {
			member[id] = true
		}
	}
	var loose []int64
	for _, f := range in.faces {
		if !member[f.ID] {
			loose = append(loose, f.ID)
		}
	}
	m := grouping.MapIdentities(grouping.MapInput{Clusters: res.Clusters, GroupOf: groupOf, Pins: in.pins,
		PrevPerson: in.prevPerson, PhotoOf: in.photoOf, Loose: loose})
	home := g.c.Home()
	year := func(unix int64) int { return time.Unix(unix, 0).In(home).Year() }
	w := ClusterWrite{Redirects: redirects, Meta: map[string]string{
		"params_version":      g.c.Params.Version,
		"clustered_at":        strconv.FormatInt(readAt.Unix(), 10),
		"group_seq":           strconv.FormatInt(seq, 10),
		"eligible_at_cluster": strconv.Itoa(res.Stats.Core + res.Stats.Attach),
	}}
	keyOf := make(map[int64]string, len(res.Clusters))
	row := func(id, cluster int64, role string, score float64) AssignRow {
		fi := m.Face[id]
		a := AssignRow{FaceID: id, ClusterID: cluster, Ident: fi.Key, How: role, Score: score}
		switch {
		case fi.Pinned:
			a.How = howPin
		case fi.Key == "":
			a.How = howNone
		}
		return a
	}
	for i := range res.Clusters {
		c := &res.Clusters[i]
		members := make([]grouping.Face, 0, len(c.Faces))
		for _, id := range c.Faces {
			members = append(members, in.byID[id])
		}
		c.Exemplars = grouping.Exemplars(members, c.Sum, g.c.Params.Exemplars, year)
		gr := GroupRow{ClusterID: c.ID, GroupID: groupOf[c.ID], PersonID: m.ClusterPerson[c.ID], Core: len(c.Faces),
			Support: c.Support, Exemplars: c.Exemplars}
		if len(c.Exemplars) > 0 {
			gr.Cover = c.Exemplars[0]
		}
		w.Groups = append(w.Groups, gr)
		keyOf[c.ID] = clusterKey(gr)
		n := float64(len(c.Faces))
		for _, id := range c.Faces {
			w.Assign = append(w.Assign, row(id, c.ID, howCore, grouping.DotF64(in.byID[id].Vec, c.Sum)/n))
		}
		for _, id := range c.Attached {
			w.Assign = append(w.Assign, row(id, c.ID, howAttach, grouping.DotF64(in.byID[id].Vec, c.Sum)/n))
		}
	}
	for _, id := range loose {
		a := AssignRow{FaceID: id, How: howNone}
		if fi := m.Face[id]; fi.Pinned && fi.Key != "" {
			a.Ident, a.How = fi.Key, howPin
		}
		w.Assign = append(w.Assign, a)
	}
	sort.Slice(w.Assign, func(i, j int) bool { return w.Assign[i].FaceID < w.Assign[j].FaceID })
	return w, keyOf
}

// Recluster runs a full grouping (contract §12.12). Its write is dropped after
// Stop, and re-mapped with fresh pins when PinSource.Gen moved meanwhile.
func (g *Grouper) Recluster(ctx context.Context) (grouping.Stats, error) {
	return g.recluster(ctx, "manual")
}

// recluster is Recluster with the trigger reason for the log line.
func (g *Grouper) recluster(ctx context.Context, reason string) (grouping.Stats, error) {
	g.mu.Lock()
	stopped := g.stopped
	g.mu.Unlock()
	if stopped {
		return grouping.Stats{}, nil
	}
	start := time.Now()
	readAt := g.c.Now()
	pinGen := g.pinGen()
	in, err := g.readRun()
	if err != nil {
		return grouping.Stats{}, err
	}
	res, err := grouping.Run(in.faces, in.pins, g.c.Params, g.c.Workers)
	if err != nil {
		return grouping.Stats{}, err
	}
	if err := ctx.Err(); err != nil {
		return res.Stats, err
	}
	w, keyOf := g.buildWrite(in, res, readAt)
	if g.beforeWrite != nil {
		g.beforeWrite()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return res.Stats, nil
	}
	if err := g.c.Index.WriteClustering(w); err != nil {
		return res.Stats, err
	}
	g.setModel(res.Clusters, keyOf)
	g.loaded, g.clustered = true, true
	if g.pinGen() != pinGen {
		if err := g.remapLocked(); err != nil {
			return res.Stats, err
		}
	}
	if !g.lastTouch.After(readAt) {
		g.touched = false
	}
	st := res.Stats
	log.Printf("faces: grouped %d faces into %d groups (%d shown) in %s (%s)",
		st.Faces, st.Clusters, st.Visible, time.Since(start).Round(time.Millisecond), reason)
	return st, nil
}

// AssignNew places the faces just saved for photoIDs (the Worker's Assigner,
// contract §12.7): marked faces go to their person, ignored ones nowhere, the
// rest to an identity when the model is sure, else to the pending pool.
// A no-op after Stop.
func (g *Grouper) AssignNew(photoIDs []string) error {
	if len(photoIDs) == 0 {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return nil
	}
	if !g.loaded {
		if err := g.loadLocked(); err != nil {
			return err
		}
	}
	stored, err := g.c.Index.PhotoFaces(photoIDs)
	if err != nil || len(stored) == 0 {
		return err
	}
	labels, canon, err := g.readPins()
	if err != nil {
		return err
	}
	labelled := labelledPhotos(labels)
	var dets []grouping.Det
	for _, f := range stored {
		if labelled[f.PhotoID] {
			dets = append(dets, grouping.Det{FaceID: f.FaceID, PhotoID: f.PhotoID, Box: f.Box})
		}
	}
	pins, _ := grouping.Reattach(labels, dets, canon)
	pinOf := make(map[int64]grouping.Pin, len(pins))
	for _, p := range pins {
		pinOf[p.FaceID] = p
	}
	now := g.c.Now().Unix()
	var rows []AssignRow
	var order []string
	open := make(map[string][]grouping.Face)
	present := make(map[string]map[string]bool)
	isNot := make(map[int64][]string)
	for _, f := range stored {
		if f.Space != g.c.Space {
			f.Vec = nil
		}
		gf := groupingFace(f)
		p := pinOf[f.FaceID]
		switch {
		case p.NotFace:
			rows = append(rows, AssignRow{FaceID: f.FaceID, How: howNone})
		case p.PersonID != "":
			key := grouping.PersonKey(p.PersonID)
			rows = append(rows, AssignRow{FaceID: f.FaceID, Ident: key, How: howPin})
			if present[f.PhotoID] == nil {
				present[f.PhotoID] = map[string]bool{}
			}
			present[f.PhotoID][key] = true
		case grouping.ClassifyTier(gf, g.c.Params) == grouping.TierIgnored:
			rows = append(rows, AssignRow{FaceID: f.FaceID, How: howNone})
		default:
			if _, ok := open[f.PhotoID]; !ok {
				order = append(order, f.PhotoID)
			}
			open[f.PhotoID] = append(open[f.PhotoID], gf)
			if len(p.IsNot) > 0 {
				isNot[f.FaceID] = p.IsNot
			}
		}
	}
	for _, photo := range order {
		decided := make(map[int64]bool)
		for _, d := range g.model.AssignPhoto(open[photo], present[photo], isNot) {
			decided[d.FaceID] = true
			if d.Accepted {
				rows = append(rows, AssignRow{FaceID: d.FaceID, ClusterID: d.Cluster, Ident: d.Key, How: howInc, Score: d.Score})
			} else {
				rows = append(rows, AssignRow{FaceID: d.FaceID, How: howPending, Score: d.Score, PendingSince: now})
			}
		}
		for _, f := range open[photo] {
			if !decided[f.ID] {
				rows = append(rows, AssignRow{FaceID: f.ID, How: howPending, PendingSince: now})
			}
		}
	}
	return g.c.Index.WriteAssign(rows)
}

// Remap re-derives identities after a label change, clusters unchanged
// (contract §12.13). A no-op after Stop. The first call on a grouper that
// has not loaded yet (the switch is off, so Run never started) loads it.
func (g *Grouper) Remap() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return nil
	}
	if !g.loaded {
		if err := g.loadLocked(); err != nil {
			return err
		}
	}
	return g.remapLocked()
}

// remapLocked is Remap under mu (contract §12.13). A stored cluster's members
// are its 'core' faces (core) and its 'attach' and 'inc' faces (attached), and
// also each 'pin' or 'none' face that still has the cluster's id, as a full
// run stores a pinned or key-less member (§12.12 step 3), so the pins on a
// cluster's own faces keep naming it. Every other face is loose. A member is
// 'pin' while pinned, 'none' without a key while marked 不是人脸 or 不是 its
// cluster's person, and otherwise has its role: the stored one, or for a
// 'pin' or 'none' face its role in the model's clusters (core or attach as
// the last run or Load placed it, else inc), so an undo puts it back at once.
// A loose face keeps its row, except that a pin makes it 'pin', 不是人脸 makes
// it 'none', and a 'pin' face whose pin is gone waits as 'pending' for the
// next full run (§12.13 step 4). Only changed face rows are written.
func (g *Grouper) remapLocked() error {
	labels, canon, err := g.readPins()
	if err != nil {
		return err
	}
	faces, err := g.c.Index.IdentFaces()
	if err != nil {
		return err
	}
	groups, err := g.c.Index.Groups()
	if err != nil {
		return err
	}
	groupOf := make(map[int64]int64, len(groups))
	byCluster := make(map[int64]*grouping.Cluster, len(groups))
	clusters := make([]*grouping.Cluster, 0, len(groups))
	for _, gr := range groups {
		groupOf[gr.ClusterID] = gr.GroupID
		c := &grouping.Cluster{ID: gr.ClusterID, Support: gr.Support}
		byCluster[gr.ClusterID] = c
		clusters = append(clusters, c)
	}
	modelRole := make(map[int64]string)
	for _, c := range g.clusters {
		for _, id := range c.Faces {
			modelRole[id] = howCore
		}
		for _, id := range c.Attached {
			modelRole[id] = howAttach
		}
	}
	labelled := labelledPhotos(labels)
	photoOf := make(map[int64]string, len(faces))
	prevPerson := make(map[int64]string)
	roleOf := make(map[int64]string) // members only
	var loose []int64
	var dets []grouping.Det
	for _, f := range faces {
		photoOf[f.FaceID] = f.PhotoID
		if labelled[f.PhotoID] {
			dets = append(dets, grouping.Det{FaceID: f.FaceID, PhotoID: f.PhotoID, Box: f.Box})
		}
		if p := prevPersonOf(f.Ident, canon); p != "" {
			prevPerson[f.FaceID] = p
		}
		c := byCluster[f.ClusterID]
		role := f.How
		if role == howPin || role == howNone {
			if role = modelRole[f.FaceID]; role == "" {
				role = howInc
			}
		}
		switch {
		case c == nil || f.How == howPending:
			loose = append(loose, f.FaceID)
		case role == howCore:
			c.Faces = append(c.Faces, f.FaceID)
			roleOf[f.FaceID] = role
		default:
			c.Attached = append(c.Attached, f.FaceID)
			roleOf[f.FaceID] = role
		}
	}
	pins, _ := grouping.Reattach(labels, dets, canon)
	pinOf := make(map[int64]grouping.Pin, len(pins))
	for _, p := range pins {
		pinOf[p.FaceID] = p
	}
	in := grouping.MapInput{GroupOf: groupOf, Pins: pins, PrevPerson: prevPerson, PhotoOf: photoOf, Loose: loose}
	for _, c := range clusters {
		in.Clusters = append(in.Clusters, *c)
	}
	m := grouping.MapIdentities(in)
	clusterPerson := make(map[int64]string, len(clusters))
	for _, c := range clusters {
		clusterPerson[c.ID] = m.ClusterPerson[c.ID]
	}
	now := g.c.Now().Unix()
	changed := make(map[int64]AssignRow)
	for _, f := range faces {
		fi := m.Face[f.FaceID]
		role, member := roleOf[f.FaceID]
		how := f.How
		switch {
		case fi.Pinned:
			how = howPin
		case pinOf[f.FaceID].NotFace:
			how = howNone
		case member && fi.Key == "":
			how = howNone
		case member: // its role, back at once when its pin or mark is gone
			how = role
		case f.How == howPin: // in no cluster, and its pin is gone (§12.13 step 4)
			how = howPending
		}
		if fi.Key == f.Ident && how == f.How {
			continue
		}
		a := AssignRow{FaceID: f.FaceID, ClusterID: f.ClusterID, Ident: fi.Key, How: how}
		if how == howPending {
			a.PendingSince = now
		}
		changed[f.FaceID] = a
	}
	if err := g.c.Index.WriteIdentities(clusterPerson, changed); err != nil {
		return err
	}
	if g.model != nil {
		keyOf := make(map[int64]string, len(g.clusters))
		for _, c := range g.clusters {
			if gid, ok := groupOf[c.ID]; ok {
				keyOf[c.ID] = clusterKey(GroupRow{GroupID: gid, PersonID: clusterPerson[c.ID]})
			}
		}
		g.model = grouping.NewModel(g.clusters, keyOf, g.c.Params)
	}
	return nil
}

// Touch records a label change: a "labels" re-cluster is due labelQuiet after
// the last Touch, and Run wakes to look.
func (g *Grouper) Touch() {
	g.mu.Lock()
	if g.stopped {
		g.mu.Unlock()
		return
	}
	g.touched = true
	g.lastTouch = g.c.Now()
	g.mu.Unlock()
	select {
	case g.wake <- struct{}{}:
	default:
	}
}

// Due is the reason a full re-cluster is due (contract §12.14), "" when
// nothing is. backlog is the detection backlog (unsettled library items).
func (g *Grouper) Due(now time.Time, backlog int) (string, error) {
	p := g.c.Params
	c, err := g.c.Index.GroupingCounts(g.c.Space, p.MinSupport)
	if err != nil {
		return "", err
	}
	g.mu.Lock()
	stopped, touched, lastTouch := g.stopped, g.touched, g.lastTouch
	g.mu.Unlock()
	switch {
	case stopped, c.Eligible == 0:
		return "", nil
	case c.ClusteredAt == 0:
		if backlog == 0 || c.NewSince >= backfillEvery {
			return "first", nil
		}
		return "", nil
	case c.ParamsVersion != p.Version:
		return "params", nil
	case c.NewSince >= backfillEvery:
		return "backfill", nil
	case backlog == 0 && c.Pending >= max(pendingMin, c.Eligible*2/100):
		return "pending", nil
	case backlog == 0 && c.Pending > 0 && now.Sub(time.Unix(c.OldestPending, 0)) >= pendingMaxAge:
		return "pending-age", nil
	case c.RemovedSince > 0 && c.RemovedSince*100 >= max(1, c.EligibleAtCluster):
		return "removed", nil
	case touched && now.Sub(lastTouch) >= labelQuiet:
		return "labels", nil
	}
	return "", nil
}

// Run loads the model, then until ctx ends or Stop: forgets the faces of
// photos gone from the library (a read error skips this for the tick),
// re-clusters when Due says so, and waits for tick, a Touch or the end.
func (g *Grouper) Run(ctx context.Context, backlog func() int, tick time.Duration) {
	if err := g.Load(); err != nil && ctx.Err() == nil {
		log.Printf("faces: grouping: %v", err)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-g.stopCh:
			return
		default:
		}
		g.forgetGone()
		n := 0
		if backlog != nil {
			n = backlog()
		}
		reason, err := g.Due(g.c.Now(), n)
		if err != nil && ctx.Err() == nil {
			log.Printf("faces: grouping: %v", err)
		}
		if reason != "" {
			if _, err := g.recluster(ctx, reason); err != nil && ctx.Err() == nil {
				log.Printf("faces: grouping: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-g.stopCh:
			return
		case <-g.wake:
		case <-time.After(tick):
		}
	}
}

// forgetGone drops the faces of photos no longer in the library, so they never
// count as pending on a node where no worker runs.
func (g *Grouper) forgetGone() {
	photos, err := g.c.Library.LibraryPhotos()
	if err != nil {
		return
	}
	inLibrary := make(map[string]bool, len(photos))
	for _, p := range photos {
		inLibrary[p.ID] = true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return
	}
	if _, err := g.c.Index.forgetFaces(inLibrary); err != nil {
		log.Printf("faces: grouping: %v", err)
	}
}

// Stop (DeleteIndex) stops the grouper for good: every later Recluster
// write-back, AssignNew and Remap is a no-op returning nil, and Run returns.
func (g *Grouper) Stop() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return
	}
	g.stopped = true
	g.model, g.clusters = nil, nil
	g.touched, g.clustered = false, false
	close(g.stopCh)
}

// ScoreVec is the best identity for v (an avatar, Task 8) by the Model's
// scorer (D38: the cluster mean at p1; top-5 mean and the split-aware
// runner-up in the p2 candidate), with its score and the runner-up's; ""
// before Load.
func (g *Grouper) ScoreVec(v []float32) (key string, s1, s2 float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.model == nil {
		return "", 0, 0
	}
	key, _, s1, s2 = g.model.Score(v, nil)
	return key, s1, s2
}

// Clustered reports whether a full grouping has run (as loaded or written by
// this grouper), false after Stop.
func (g *Grouper) Clustered() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.clustered
}
