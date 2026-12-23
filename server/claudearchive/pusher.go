package claudearchive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Piece is how much of a file goes in one request.
const Piece = 8 << 20

// mtimeSlack absorbs file systems that keep change times coarsely.
const mtimeSlack = 2000

// Remote is the 主节点's copy as a host reaches it.
type Remote interface {
	Manifest(ctx context.Context, host string) (map[string]File, error)
	// Write sends one piece; ErrMismatch when an append does not fit.
	Write(ctx context.Context, p Put) (int64, error)
}

// Pusher keeps the 主节点's copy of one host's records folder current.
type Pusher struct {
	// Root is the folder to keep (~/.claude/projects).
	Root func() string
	// Target is this host's name and the copy to send to; ok is false when
	// there is none to reach right now.
	Target func() (host string, r Remote, ok bool)
	// Every is how often to look (default 10 minutes).
	Every time.Duration
	Logf  func(format string, args ...any)
}

// Run looks soon after start and then every Every, until ctx ends.
func (p *Pusher) Run(ctx context.Context) {
	every := p.Every
	if every <= 0 {
		every = 10 * time.Minute
	}
	wait := time.Minute // let 主机互联 connect first
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = every
		if st, err := p.Once(ctx); err != nil && ctx.Err() == nil {
			p.logf("claude records: %v", err)
		} else if st.Files > 0 {
			p.logf("claude records: sent %d files, %d bytes", st.Files, st.Bytes)
		}
	}
}

// Stats is what one pass sent.
type Stats struct {
	Files int
	Bytes int64
}

// Once sends everything that changed since the copy last saw it.
func (p *Pusher) Once(ctx context.Context) (Stats, error) {
	var st Stats
	host, r, ok := p.Target()
	if !ok {
		return st, nil
	}
	root := p.Root()
	if root == "" {
		return st, nil
	}
	local, err := Scan(root)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	have, err := r.Manifest(ctx, host)
	if err != nil {
		return st, err
	}
	var firstErr error
	for _, f := range local {
		if ctx.Err() != nil {
			return st, ctx.Err()
		}
		old, known := have[f.Path]
		if known && old.Size == f.Size && abs(old.Mtime-f.Mtime) <= mtimeSlack {
			continue
		}
		from := int64(0)
		// Only transcripts grow at the end; anything else (memory notes) is
		// edited in the middle and goes whole.
		if known && old.Size > 0 && old.Size < f.Size && strings.HasSuffix(f.Path, ".jsonl") {
			from = old.Size
		}
		n, err := p.send(ctx, r, host, root, f, from)
		if errors.Is(err, ErrMismatch) && from > 0 {
			n, err = p.send(ctx, r, host, root, f, 0)
		}
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // gone since the scan
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", f.Path, err)
			}
			continue
		}
		st.Files++
		st.Bytes += n
	}
	return st, firstErr
}

// send sends f from offset from to the end it had at the scan.
func (p *Pusher) send(ctx context.Context, r Remote, host, root string, f File, from int64) (int64, error) {
	fh, err := os.Open(filepath.Join(root, filepath.FromSlash(f.Path)))
	if err != nil {
		return 0, err
	}
	defer fh.Close()
	end := f.Size
	if info, err := fh.Stat(); err == nil && info.Size() < end {
		end = info.Size() // shrank since the scan
	}
	off := from
	for first := true; first || off < end; first = false {
		n := end - off
		if n > Piece {
			n = Piece
		}
		put := Put{Host: host, Path: f.Path, Offset: off, Mtime: f.Mtime, Final: off+n >= end,
			Data: io.NewSectionReader(fh, off, n)}
		if off > 0 {
			if put.Check, err = TailSum(fh, off); err != nil {
				return off - from, err
			}
		}
		if _, err := r.Write(ctx, put); err != nil {
			return off - from, err
		}
		off += n
	}
	return end - from, nil
}

func (p *Pusher) logf(format string, args ...any) {
	if p.Logf != nil {
		p.Logf(format, args...)
	}
}

func abs(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

// Local is the copy on this very node (the 主节点 keeping its own records).
type Local struct{ S *Store }

func (l Local) Manifest(_ context.Context, host string) (map[string]File, error) {
	return l.S.Manifest(host)
}

func (l Local) Write(_ context.Context, p Put) (int64, error) { return l.S.Write(p) }
