package inventory

import (
	"context"
	"strings"
)

type Folder struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	ParentID *int64 `json:"parent_id"`
}

func (s *Store) ListFolders(ctx context.Context) ([]Folder, error) {
	rows, err := s.db.Query(ctx, "SELECT id,name,parent_id FROM host_folders ORDER BY name,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Folder{}
	for rows.Next() {
		var f Folder
		if err := rows.Scan(&f.ID, &f.Name, &f.ParentID); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) CreateFolder(ctx context.Context, name string, parent *int64) (*Folder, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 || strings.Contains(name, "/") {
		return nil, invalid("use a folder name of 1–100 characters without slashes")
	}
	f := Folder{Name: name, ParentID: parent}
	// Resolve the parent before inserting, so even a supplied future ID cannot create a cycle.
	err := s.db.QueryRow(ctx, `INSERT INTO host_folders (name,parent_id)
  SELECT $1,$2::bigint WHERE $2::bigint IS NULL OR EXISTS (SELECT 1 FROM host_folders WHERE id=$2)
  RETURNING id`, name, parent).Scan(&f.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	return &f, nil
}

func (s *Store) DeleteFolder(ctx context.Context, id int64) (string, error) {
	var name string
	err := s.db.QueryRow(ctx, "DELETE FROM host_folders WHERE id=$1 RETURNING name", id).Scan(&name)
	return name, mapErr(err)
}
