package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
)

// agentsCopiedKey marks a database that has taken 电脑上的 AI's tables from
// the node's rwc.db (rwc 核心与插件分层 step 4): its value is the
// file they came from, or "none" when there was nothing to take.
const agentsCopiedKey = "rwc.copied_from_core"

// Path is the database file.
func (db *DB) Path() string { return db.path }

// agentTables are 电脑上的 AI's tables (migrateAgents).
var agentTables = []string{"agent_threads", "agent_events", "agent_commands", "agent_settings"}

// CopyAgentsFrom copies 电脑上的 AI's conversations, their timelines, the
// commands carried out and this computer's AI settings (the Claude login,
// 允许手机控制) from the database file at path into db, once. The file is
// only read. It reports the conversations copied; a later call copies
// nothing.
func (db *DB) CopyAgentsFrom(path string) (int, error) {
	done, err := db.AgentSetting(agentsCopiedKey)
	if err != nil {
		return 0, err
	}
	if done != "" {
		return 0, nil
	}
	if path == "" || path == db.path {
		return 0, db.SetAgentSetting(agentsCopiedKey, "none")
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return 0, db.SetAgentSetting(agentsCopiedKey, "none")
	}

	ctx := context.Background()
	conn, err := db.conn.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS core`, path); err != nil {
		return 0, fmt.Errorf("attach %s: %w", path, err)
	}
	defer conn.ExecContext(ctx, `DETACH DATABASE core`)

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	threads := 0
	for _, t := range agentTables {
		cols, err := sharedColumns(ctx, tx, t)
		if err != nil {
			return 0, err
		}
		if len(cols) == 0 { // the old file has no such table
			continue
		}
		list := strings.Join(cols, ", ")
		res, err := tx.ExecContext(ctx, fmt.Sprintf(`INSERT OR IGNORE INTO main.%s (%s) SELECT %s FROM core.%s`, t, list, list, t))
		if err != nil {
			return 0, fmt.Errorf("copy %s: %w", t, err)
		}
		if t == "agent_threads" {
			n, _ := res.RowsAffected()
			threads = int(n)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO main.agent_settings (key, value) VALUES (?, ?)`, agentsCopiedKey, path); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return threads, nil
}

// sharedColumns are the columns table has both here and in core, in this
// database's order: a column added since is left to its default.
func sharedColumns(ctx context.Context, tx *sql.Tx, table string) ([]string, error) {
	cols := func(schema string) ([]string, error) {
		rows, err := tx.QueryContext(ctx, fmt.Sprintf(`PRAGMA %s.table_info(%s)`, schema, table))
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var (
				cid, notNull, pk int
				name, typ        string
				dflt             sql.NullString
			)
			if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
				return nil, err
			}
			out = append(out, name)
		}
		return out, rows.Err()
	}
	here, err := cols("main")
	if err != nil {
		return nil, err
	}
	there, err := cols("core")
	if err != nil {
		return nil, err
	}
	in := map[string]bool{}
	for _, c := range there {
		in[c] = true
	}
	var out []string
	for _, c := range here {
		if in[c] {
			out = append(out, c)
		}
	}
	return out, nil
}
