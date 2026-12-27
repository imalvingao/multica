package migrations

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// embeddedFS carries the independent collab migration files so the migration
// command does not depend on filesystem layout at runtime.
//
//go:embed v01/*.sql
var embeddedFS embed.FS

// Migration is one versioned collab migration pair. Version is the path under
// the embedded migration root with dots instead of slashes, e.g.
// "v01.0001_shared_foundation".
type Migration struct {
	Version  string
	UpPath   string
	DownPath string
	UpSQL    string
	DownSQL  string
	Checksum string
}

// LoadPlan reads all paired up/down SQL files from fsys. Both directions are
// required. Other files (such as documentation) are ignored.
func LoadPlan(fsys fs.FS) ([]Migration, error) {
	if fsys == nil {
		return nil, fmt.Errorf("migration filesystem is nil")
	}

	ups := make(map[string]string)
	downs := make(map[string]string)
	err := fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		switch {
		case strings.HasSuffix(name, ".up.sql"):
			stem := strings.TrimSuffix(name, ".up.sql")
			if _, exists := ups[stem]; exists {
				return fmt.Errorf("duplicate collab migration %q", stem)
			}
			ups[stem] = name
		case strings.HasSuffix(name, ".down.sql"):
			stem := strings.TrimSuffix(name, ".down.sql")
			if _, exists := downs[stem]; exists {
				return fmt.Errorf("duplicate collab migration %q", stem)
			}
			downs[stem] = name
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk collab migrations: %w", err)
	}
	for stem := range downs {
		if _, ok := ups[stem]; !ok {
			return nil, fmt.Errorf("collab down migration %q has no matching up migration", stem)
		}
	}
	if len(ups) == 0 {
		return nil, fmt.Errorf("no collab migrations (.up.sql) found")
	}

	stems := make([]string, 0, len(ups))
	for stem := range ups {
		stems = append(stems, stem)
	}
	sort.Strings(stems)

	plan := make([]Migration, 0, len(stems))
	for _, stem := range stems {
		downPath, ok := downs[stem]
		if !ok {
			return nil, fmt.Errorf("collab migration %q is missing its .down.sql file", stem)
		}
		version := strings.ReplaceAll(path.Clean(stem), "/", ".")
		if version == "" || strings.HasPrefix(version, ".") {
			return nil, fmt.Errorf("invalid collab migration version derived from %q", stem)
		}
		upSQL, err := fs.ReadFile(fsys, ups[stem])
		if err != nil {
			return nil, fmt.Errorf("read collab migration %q: %w", ups[stem], err)
		}
		downSQL, err := fs.ReadFile(fsys, downPath)
		if err != nil {
			return nil, fmt.Errorf("read collab migration %q: %w", downPath, err)
		}
		plan = append(plan, Migration{
			Version:  version,
			UpPath:   ups[stem],
			DownPath: downPath,
			UpSQL:    string(upSQL),
			DownSQL:  string(downSQL),
			Checksum: Checksum(string(upSQL), string(downSQL)),
		})
	}
	return plan, nil
}

// Checksum hashes the paired up/down SQL so modifying either rollback or apply
// SQL after it was recorded in schema_version is detected.
func Checksum(upSQL, downSQL string) string {
	h := sha256.New()
	h.Write([]byte(upSQL))
	h.Write([]byte{0})
	h.Write([]byte(downSQL))
	return hex.EncodeToString(h.Sum(nil))
}
