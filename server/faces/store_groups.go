package faces

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strconv"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/vision"
)

// StoredFace is a face as grouping reads it.
type StoredFace struct {
	FaceID                       int64
	PhotoID                      string
	Box                          grouping.Box
	WidthPx, Quality, Yaw, Pitch float64
	Space                        string
	Vec                          []float32 // unit; nil without an embedding
}

// storedFaceColumns is what scanStoredFace reads, in its order.
const storedFaceColumns = `face_id, photo_id, x, y, w, h, width_px, quality, yaw, pitch, space, embedding`

// scanStoredFace reads one storedFaceColumns row. The vector is decoded only
// when keep says the face's space is wanted.
func scanStoredFace(rows *sql.Rows, keep func(space string) bool) (StoredFace, error) {
	var f StoredFace
	var emb []byte
	if err := rows.Scan(&f.FaceID, &f.PhotoID, &f.Box.X, &f.Box.Y, &f.Box.W, &f.Box.H,
		&f.WidthPx, &f.Quality, &f.Yaw, &f.Pitch, &f.Space, &emb); err != nil {
		return f, err
	}
	if len(emb) > 0 && keep(f.Space) {
		f.Vec = faceVec(emb)
	}
	return f, nil
}

// faceVec decodes a stored embedding and normalizes it again (the sums and
// dot products assume unit vectors). A malformed blob, one of the wrong
// length or a zero vector counts as no embedding.
func faceVec(b []byte) []float32 {
	v, err := vision.DecodeHalf(b)
	if err != nil || len(v) != EmbeddingDim || vision.Normalize(v) == 0 {
		return nil
	}
	return v
}

// ClusterInput reads every face, by face id. Only faces of space carry a
// vector; a face of another space comes with Vec nil (grouping ignores it).
func (x *Index) ClusterInput(space string) ([]StoredFace, error) {
	rows, err := x.db.Query(`SELECT ` + storedFaceColumns + ` FROM faces ORDER BY face_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keep := func(s string) bool { return s == space }
	var out []StoredFace
	for rows.Next() {
		f, err := scanStoredFace(rows, keep)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// PhotoFaces reads the faces of photoIDs through one prepared statement (one
// query per photo), by photo in the order given, then face id; a repeated id
// is read once. Every embedding is decoded, and Space says which model made it.
func (x *Index) PhotoFaces(photoIDs []string) ([]StoredFace, error) {
	stmt, err := x.db.Prepare(`SELECT ` + storedFaceColumns + ` FROM faces WHERE photo_id = ? ORDER BY face_id`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	keep := func(string) bool { return true }
	seen := make(map[string]bool, len(photoIDs))
	var out []StoredFace
	for _, id := range photoIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		rows, err := stmt.Query(id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			f, err := scanStoredFace(rows, keep)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, f)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Boxes reads the face boxes of photoIDs (no vectors) through one prepared
// statement, by photo in the order given, then face id; a repeated id is
// read once.
func (x *Index) Boxes(photoIDs []string) ([]grouping.Det, error) {
	stmt, err := x.db.Prepare(`SELECT face_id, photo_id, x, y, w, h FROM faces WHERE photo_id = ? ORDER BY face_id`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	seen := make(map[string]bool, len(photoIDs))
	var out []grouping.Det
	for _, id := range photoIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		rows, err := stmt.Query(id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var d grouping.Det
			if err := rows.Scan(&d.FaceID, &d.PhotoID, &d.Box.X, &d.Box.Y, &d.Box.W, &d.Box.H); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, d)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// AssignRow is one face_assign row.
type AssignRow struct {
	FaceID       int64
	ClusterID    int64 // 0 = none
	Ident, How   string
	Score        float64
	PendingSince int64
}

// GroupRow is one face_groups row.
type GroupRow struct {
	ClusterID, GroupID int64
	PersonID           string
	Core, Support      int
	Cover              int64
	Exemplars          []int64
}

// Assignments reads every face_assign row, by face id.
func (x *Index) Assignments() ([]AssignRow, error) {
	rows, err := x.db.Query(`SELECT face_id, coalesce(cluster_id, 0), ident, how, score, pending_since FROM face_assign ORDER BY face_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AssignRow
	for rows.Next() {
		var a AssignRow
		if err := rows.Scan(&a.FaceID, &a.ClusterID, &a.Ident, &a.How, &a.Score, &a.PendingSince); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Groups reads every face_groups row, by cluster id. Exemplars is never nil.
func (x *Index) Groups() ([]GroupRow, error) {
	rows, err := x.db.Query(`SELECT cluster_id, group_id, person_id, core, support, cover_face, exemplars FROM face_groups ORDER BY cluster_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GroupRow
	for rows.Next() {
		var g GroupRow
		var ex string
		if err := rows.Scan(&g.ClusterID, &g.GroupID, &g.PersonID, &g.Core, &g.Support, &g.Cover, &ex); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(ex), &g.Exemplars) != nil || g.Exemplars == nil {
			g.Exemplars = []int64{}
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// Redirects maps every retired group number to the group that took its faces.
func (x *Index) Redirects() (map[int64]int64, error) {
	rows, err := x.db.Query(`SELECT old_group, new_group FROM group_redirects`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]int64)
	for rows.Next() {
		var o, n int64
		if err := rows.Scan(&o, &n); err != nil {
			return nil, err
		}
		out[o] = n
	}
	return out, rows.Err()
}

// ClusterWrite is a full run's result.
type ClusterWrite struct {
	Assign    []AssignRow
	Groups    []GroupRow
	Redirects map[int64]int64 // added; chains collapsed on write
	Meta      map[string]string
}

// upsertAssign writes a whole face_assign row, unless the face is gone.
const upsertAssign = `INSERT INTO face_assign (face_id, cluster_id, ident, how, score, pending_since)
	SELECT ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM faces WHERE face_id = ?)
	ON CONFLICT(face_id) DO UPDATE SET cluster_id = excluded.cluster_id, ident = excluded.ident,
		how = excluded.how, score = excluded.score, pending_since = excluded.pending_since`

// clusterArg is a cluster id as stored: NULL for none.
func clusterArg(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// clusterMetaTx sets one face_meta key inside tx.
func clusterMetaTx(tx *sql.Tx, key, value string) error {
	_, err := tx.Exec(`INSERT INTO face_meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// WriteClustering stores a full run in one tx:
//  1. replace face_groups;
//  2. upsert face_assign for listed faces that still exist;
//  3. face_assign rows whose cluster_id is no longer in face_groups → cluster_id NULL, an empty ident, how pending, pending_since now;
//  4. insert redirects (rewrite old→x chains);
//  5. set meta (new_since_cluster=0, removed_since_cluster=0, then w.Meta: clustered_at, params_version, group_seq, eligible_at_cluster).
//
// "now" is w.Meta["clustered_at"] when it is a number, else the clock.
func (x *Index) WriteClustering(w ClusterWrite) error {
	now := time.Now().Unix()
	if v, err := strconv.ParseInt(w.Meta["clustered_at"], 10, 64); err == nil {
		now = v
	}
	tx, err := x.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM face_groups`); err != nil {
		return err
	}
	groupStmt, err := tx.Prepare(`INSERT INTO face_groups (cluster_id, group_id, person_id, core, support, cover_face, exemplars) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer groupStmt.Close()
	for _, g := range w.Groups {
		ex := g.Exemplars
		if ex == nil {
			ex = []int64{}
		}
		b, err := json.Marshal(ex)
		if err != nil {
			return err
		}
		if _, err := groupStmt.Exec(g.ClusterID, g.GroupID, g.PersonID, g.Core, g.Support, g.Cover, string(b)); err != nil {
			return err
		}
	}
	assignStmt, err := tx.Prepare(upsertAssign)
	if err != nil {
		return err
	}
	defer assignStmt.Close()
	for _, a := range w.Assign {
		if _, err := assignStmt.Exec(a.FaceID, clusterArg(a.ClusterID), a.Ident, a.How, a.Score, a.PendingSince, a.FaceID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE face_assign SET cluster_id = NULL, ident = '', how = 'pending', pending_since = ?
		WHERE cluster_id IS NOT NULL AND cluster_id NOT IN (SELECT cluster_id FROM face_groups)`, now); err != nil {
		return err
	}
	olds := make([]int64, 0, len(w.Redirects))
	for o := range w.Redirects {
		olds = append(olds, o)
	}
	sort.Slice(olds, func(i, j int) bool { return olds[i] < olds[j] })
	for _, o := range olds {
		n := w.Redirects[o]
		if o == n {
			continue
		}
		if _, err := tx.Exec(`UPDATE group_redirects SET new_group = ? WHERE new_group = ?`, n, o); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO group_redirects (old_group, new_group) VALUES (?, ?)
			ON CONFLICT(old_group) DO UPDATE SET new_group = excluded.new_group`, o, n); err != nil {
			return err
		}
	}
	if err := clusterMetaTx(tx, "new_since_cluster", "0"); err != nil {
		return err
	}
	if err := clusterMetaTx(tx, "removed_since_cluster", "0"); err != nil {
		return err
	}
	keys := make([]string, 0, len(w.Meta))
	for k := range w.Meta {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := clusterMetaTx(tx, k, w.Meta[k]); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	x.gen.Add(1)
	return nil
}

// WriteAssign upserts rows in one tx, skipping faces no longer present.
func (x *Index) WriteAssign(rows []AssignRow) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := x.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(upsertAssign)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, a := range rows {
		if _, err := stmt.Exec(a.FaceID, clusterArg(a.ClusterID), a.Ident, a.How, a.Score, a.PendingSince, a.FaceID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	x.gen.Add(1)
	return nil
}

// WriteIdentities sets face_groups.person_id and face_assign.ident/how (and
// pending_since) for the given ids, one tx. An existing face_assign row keeps
// its cluster_id and score; a face without one gets the whole row; a face no
// longer present is skipped.
func (x *Index) WriteIdentities(clusterPerson map[int64]string, faces map[int64]AssignRow) error {
	if len(clusterPerson) == 0 && len(faces) == 0 {
		return nil
	}
	tx, err := x.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	clusters := make([]int64, 0, len(clusterPerson))
	for id := range clusterPerson {
		clusters = append(clusters, id)
	}
	sort.Slice(clusters, func(i, j int) bool { return clusters[i] < clusters[j] })
	for _, id := range clusters {
		if _, err := tx.Exec(`UPDATE face_groups SET person_id = ? WHERE cluster_id = ?`, clusterPerson[id], id); err != nil {
			return err
		}
	}
	ids := make([]int64, 0, len(faces))
	for id := range faces {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	stmt, err := tx.Prepare(`INSERT INTO face_assign (face_id, cluster_id, ident, how, score, pending_since)
		SELECT ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM faces WHERE face_id = ?)
		ON CONFLICT(face_id) DO UPDATE SET ident = excluded.ident, how = excluded.how, pending_since = excluded.pending_since`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, id := range ids {
		a := faces[id]
		if _, err := stmt.Exec(id, clusterArg(a.ClusterID), a.Ident, a.How, a.Score, a.PendingSince, id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	x.gen.Add(1)
	return nil
}

// IdentFace is a face as the people reads see it (no vector).
type IdentFace struct {
	FaceID           int64
	PhotoID          string
	Box              grouping.Box
	WidthPx, Quality float64
	ClusterID        int64
	Ident, How       string
}

// IdentFaces reads every face row LEFT JOIN face_assign, by face id; a face
// without a face_assign row has ClusterID 0 and empty Ident and How.
func (x *Index) IdentFaces() ([]IdentFace, error) {
	rows, err := x.db.Query(`SELECT f.face_id, f.photo_id, f.x, f.y, f.w, f.h, f.width_px, f.quality,
		coalesce(a.cluster_id, 0), coalesce(a.ident, ''), coalesce(a.how, '')
		FROM faces f LEFT JOIN face_assign a ON a.face_id = f.face_id ORDER BY f.face_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IdentFace
	for rows.Next() {
		var f IdentFace
		if err := rows.Scan(&f.FaceID, &f.PhotoID, &f.Box.X, &f.Box.Y, &f.Box.W, &f.Box.H, &f.WidthPx, &f.Quality,
			&f.ClusterID, &f.Ident, &f.How); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// FrontCamera maps each photo whose lens is known (front_camera NOT NULL) to
// whether the front camera took it.
func (x *Index) FrontCamera() (map[string]bool, error) {
	rows, err := x.db.Query(`SELECT photo_id, front_camera FROM face_analysis WHERE front_camera IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var id string
		var front int
		if err := rows.Scan(&id, &front); err != nil {
			return nil, err
		}
		out[id] = front == 1
	}
	return out, rows.Err()
}

// FaceShape is a face's stored five points, raw embedding norm and the pixel
// size of the preview its photo was read at: what facecalib's alignment
// diagnostics read.
type FaceShape struct {
	FaceID        int64
	Landmarks     [][2]float64 // as stored (normalized, top-left origin); nil when none or unreadable
	Norm          float64      // raw embedding norm before normalization; 0 without one
	Width, Height int          // face_analysis width and height; 0 when unknown
}

// FaceShapes reads every face's FaceShape, by face id.
func (x *Index) FaceShapes() ([]FaceShape, error) {
	rows, err := x.db.Query(`SELECT f.face_id, f.landmarks, f.norm, COALESCE(a.width, 0), COALESCE(a.height, 0)
		FROM faces f LEFT JOIN face_analysis a ON a.photo_id = f.photo_id ORDER BY f.face_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FaceShape
	for rows.Next() {
		var f FaceShape
		var lm string
		if err := rows.Scan(&f.FaceID, &lm, &f.Norm, &f.Width, &f.Height); err != nil {
			return nil, err
		}
		var pts [][2]float64
		if json.Unmarshal([]byte(lm), &pts) == nil && len(pts) > 0 {
			f.Landmarks = pts
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// GroupingCounts is what the re-cluster triggers and the status read.
type GroupingCounts struct {
	Eligible          int    // faces with an embedding in space
	Pending           int    // how='pending'
	OldestPending     int64  // min pending_since, 0 when none
	NewSince          int    // meta new_since_cluster
	RemovedSince      int    // meta removed_since_cluster
	EligibleAtCluster int    // meta eligible_at_cluster
	ClusteredAt       int64  // meta clustered_at, 0 = never
	ParamsVersion     string // meta params_version
	Visible           int    // face_groups rows with support >= minSupport
}

// GroupingCounts reads the counts. A meta value that is absent or not a
// number counts as 0.
func (x *Index) GroupingCounts(space string, minSupport int) (GroupingCounts, error) {
	var c GroupingCounts
	if err := x.db.QueryRow(`SELECT count(*) FROM faces WHERE space = ? AND embedding IS NOT NULL`, space).Scan(&c.Eligible); err != nil {
		return c, err
	}
	if err := x.db.QueryRow(`SELECT count(*), coalesce(min(pending_since), 0) FROM face_assign WHERE how = 'pending'`).Scan(&c.Pending, &c.OldestPending); err != nil {
		return c, err
	}
	if err := x.db.QueryRow(`SELECT count(*) FROM face_groups WHERE support >= ?`, minSupport).Scan(&c.Visible); err != nil {
		return c, err
	}
	rows, err := x.db.Query(`SELECT key, value FROM face_meta`)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return c, err
		}
		n, _ := strconv.ParseInt(v, 10, 64)
		switch k {
		case "new_since_cluster":
			c.NewSince = int(n)
		case "removed_since_cluster":
			c.RemovedSince = int(n)
		case "eligible_at_cluster":
			c.EligibleAtCluster = int(n)
		case "clustered_at":
			c.ClusteredAt = n
		case "params_version":
			c.ParamsVersion = v
		}
	}
	return c, rows.Err()
}
