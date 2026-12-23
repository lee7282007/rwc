// Package watch notices when a storage node stops sending heartbeats and tells
// its owner.
//
// A node went down for five days and later for two, and in both cases the
// first anyone knew was a phone that had quietly stopped backing up. The
// registry already receives every node's heartbeat, so it is the one place that
// can see a node go quiet.
package watch

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/lee7282007/rwc/registry/database"
)

type Kind string

const (
	KindOffline   Kind = "offline"
	KindRecovered Kind = "recovered"
)

type Alert struct {
	Kind     Kind
	NodeID   string
	NodeName string
	// When the node went quiet: its last heartbeat.
	Since time.Time
	// How long it has been, or was, offline.
	Downtime    time.Duration
	OwnerPhones []string
}

var beijing = time.FixedZone("CST", 8*3600)

func (a Alert) Text() string {
	switch a.Kind {
	case KindRecovered:
		return fmt.Sprintf("【任我存】存储节点「%s」已恢复在线,本次离线约 %s。", a.NodeName, human(a.Downtime))
	default:
		return fmt.Sprintf("【任我存】存储节点「%s」已离线 %s(最后在线 %s)。手机暂时无法备份,请检查这台电脑是否开机、任我存是否在运行。",
			a.NodeName, human(a.Downtime), a.Since.In(beijing).Format("01-02 15:04"))
	}
}

func human(d time.Duration) string {
	d = d.Truncate(time.Minute)
	h, m := int(d.Hours()), int(d.Minutes())%60
	switch {
	case h >= 24:
		return fmt.Sprintf("%d天%d小时", h/24, h%24)
	case h > 0:
		return fmt.Sprintf("%d小时%d分钟", h, m)
	default:
		return fmt.Sprintf("%d分钟", m)
	}
}

type Notifier interface {
	Notify(ctx context.Context, a Alert) error
}

// Watcher compares each node's last heartbeat with what it saw before and
// alerts on the change, not the condition: a node found offline the first time
// it is looked at never raises an alert, so switching the watcher on doesn't
// report every node that died long ago.
type Watcher struct {
	DB           *database.DB
	OfflineAfter time.Duration
	Notifier     Notifier
	Now          func() time.Time
}

func (w *Watcher) Check(ctx context.Context) error {
	now := w.Now().UTC()
	nodes, err := w.DB.ListServerNodesForWatch()
	if err != nil {
		return fmt.Errorf("list nodes: %w", err)
	}
	for _, n := range nodes {
		if err := w.checkNode(ctx, now, n); err != nil {
			log.Printf("watch: node %s: %v", n.NodeID, err)
		}
	}
	return nil
}

func (w *Watcher) checkNode(ctx context.Context, now time.Time, n database.WatchedNode) error {
	online := n.LastSeen != nil && now.Sub(*n.LastSeen) < w.OfflineAfter
	st, known, err := w.DB.GetNodeWatchState(n.NodeID)
	if err != nil {
		return err
	}

	switch {
	case !known:
		since := now
		if !online && n.LastSeen != nil {
			since = *n.LastSeen
		}
		return w.DB.SetNodeWatchState(n.NodeID, database.NodeWatchState{Online: online, Since: since})

	case st.Online && !online:
		since := now
		if n.LastSeen != nil {
			since = *n.LastSeen
		}
		st = database.NodeWatchState{Online: false, Since: since, AlertPending: true}
		if err := w.DB.SetNodeWatchState(n.NodeID, st); err != nil {
			return err
		}

	case !st.Online && online:
		if st.Alerted {
			back := *n.LastSeen
			if err := w.deliver(ctx, n, Alert{Kind: KindRecovered, Since: st.Since, Downtime: back.Sub(st.Since)}); err != nil {
				log.Printf("watch: recovery notice for %s not delivered: %v", n.NodeName, err)
			}
		}
		return w.DB.SetNodeWatchState(n.NodeID, database.NodeWatchState{Online: true, Since: now})
	}

	if !online && st.AlertPending {
		if err := w.deliver(ctx, n, Alert{Kind: KindOffline, Since: st.Since, Downtime: now.Sub(st.Since)}); err != nil {
			// Left pending: the next check tries again.
			return fmt.Errorf("offline alert not delivered, will retry: %w", err)
		}
		st.AlertPending, st.Alerted = false, true
		return w.DB.SetNodeWatchState(n.NodeID, st)
	}
	return nil
}

func (w *Watcher) deliver(ctx context.Context, n database.WatchedNode, a Alert) error {
	a.NodeID, a.NodeName = n.NodeID, n.NodeName
	phones, err := w.DB.NodeOwnerPhones(n.NodeID)
	if err != nil {
		return err
	}
	a.OwnerPhones = phones
	return w.Notifier.Notify(ctx, a)
}

// Run checks on an interval until ctx is cancelled.
func (w *Watcher) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := w.Check(ctx); err != nil {
			log.Printf("watch: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
