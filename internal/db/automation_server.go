package db

import (
	"context"
	"database/sql"
	"errors"
)

type ServerSummary struct {
	ID           int64  `db:"id" json:"id"`
	Name         string `db:"name" json:"name"`
	Type         int16  `db:"type" json:"type"`
	Category     int64  `db:"category" json:"category"`
	AllowMonitor bool   `db:"allow_monitor" json:"allow_monitor"`
}

func ListServersPage(ctx context.Context, teamID, cursor int64, limit int) ([]ServerSummary, error) {
	servers := make([]ServerSummary, 0, limit)
	err := Db.SelectContext(ctx, &servers, `SELECT id, name, type, category, allow_monitor
		FROM servers WHERE team_id = $1 AND ($2::bigint = 0 OR id < $2) ORDER BY id DESC LIMIT $3`, teamID, cursor, limit)
	return servers, err
}

type ServerMetadataPatch struct {
	Name         *string `json:"name"`
	Category     *int64  `json:"category"`
	Weight       *int    `json:"weight"`
	Note         *string `json:"note"`
	AllowMonitor *bool   `json:"allow_monitor"`
}

func PatchServerMetadata(ctx context.Context, teamID, serverID int64, patch ServerMetadataPatch) (bool, error) {
	tx, err := Db.BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	if patch.Category != nil {
		var categoryID int64
		err = tx.GetContext(ctx, &categoryID, `SELECT id FROM categories
			WHERE team = $1 AND id = $2 FOR KEY SHARE`, teamID, *patch.Category)
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrServerCategoryNotFound
		}
		if err != nil {
			return false, err
		}
	}
	var allowMonitor bool
	err = tx.GetContext(ctx, &allowMonitor, `SELECT allow_monitor FROM servers
		WHERE team_id = $1 AND id = $2 FOR UPDATE`, teamID, serverID)
	if err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE servers SET name = COALESCE($3, name),
		category = COALESCE($4, category), weight = COALESCE($5, weight),
		allow_monitor = COALESCE($6, allow_monitor) WHERE team_id = $1 AND id = $2`,
		teamID, serverID, patch.Name, patch.Category, patch.Weight, patch.AllowMonitor)
	if err != nil {
		return false, err
	}
	if patch.Note != nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO server_info (sid, note) VALUES ($1, $2)
			ON CONFLICT (sid) DO UPDATE SET note = EXCLUDED.note`, serverID, *patch.Note)
		if err != nil {
			return false, err
		}
	}
	return patch.AllowMonitor != nil && *patch.AllowMonitor != allowMonitor, tx.Commit()
}
