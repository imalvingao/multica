package migrations

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
)

// embeddedFS carries the independent collab migration files so the migration
// command does not depend on filesystem layout at runtime.
//
//go:embed v01/*.sql v02/*.sql
var embeddedFS embed.FS

// ConcurrentIndexSpec identifies one single-statement concurrent index
// migration and the index it creates. The runner registers an invalid-index
// cleanup for every entry and verifies the relation belongs to this target
// before dropping a leftover, so a foreign object is never adopted.
type ConcurrentIndexSpec struct {
	Schema string
	Table  string
	Name   string
	Unique bool
}

// Migration is one versioned collab migration pair. Version is the path under
// the embedded migration root with dots instead of slashes, e.g.
// "v01.0001_shared_foundation".
type Migration struct {
	Version         string
	UpPath          string
	DownPath        string
	UpSQL           string
	DownSQL         string
	Checksum        string
	ConcurrentIndex *ConcurrentIndexSpec
}

// LoadPlan reads all paired up/down SQL files from fsys. Both directions are
// required. Concurrent index migrations must be a single statement in each
// direction and name the same index; every other explicit index statement must
// also use CONCURRENTLY. Other files (such as documentation) are ignored.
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
		indexSpec, err := analyzeMigration(version, string(upSQL), string(downSQL))
		if err != nil {
			return nil, err
		}
		plan = append(plan, Migration{
			Version:         version,
			UpPath:          ups[stem],
			DownPath:        downPath,
			UpSQL:           string(upSQL),
			DownSQL:         string(downSQL),
			Checksum:        Checksum(string(upSQL), string(downSQL)),
			ConcurrentIndex: indexSpec,
		})
	}
	return plan, nil
}

// ConcurrentIndexCleanups returns the invalid-index cleanup registration for
// every concurrent index migration in plan, keyed by version.
func ConcurrentIndexCleanups(plan []Migration) map[string]ConcurrentIndexSpec {
	cleanups := make(map[string]ConcurrentIndexSpec)
	for _, migration := range plan {
		if migration.ConcurrentIndex != nil {
			cleanups[migration.Version] = *migration.ConcurrentIndex
		}
	}
	return cleanups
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

var (
	sqlBlockCommentRe    = regexp.MustCompile(`(?s)/\*.*?\*/`)
	sqlLineCommentRe     = regexp.MustCompile(`--[^\n]*`)
	createIndexRe        = regexp.MustCompile(`(?i)\bCREATE\s+(?:UNIQUE\s+)?INDEX\b(\s+CONCURRENTLY\b)?`)
	dropIndexRe          = regexp.MustCompile(`(?i)\bDROP\s+INDEX\b(\s+CONCURRENTLY\b)?`)
	concurrentIndexOpRe  = regexp.MustCompile(`(?i)\b(?:CREATE\s+(?:UNIQUE\s+)?|DROP\s+)INDEX\s+CONCURRENTLY\b`)
	createConcurrentRe   = regexp.MustCompile(`(?is)^CREATE\s+(UNIQUE\s+)?INDEX\s+CONCURRENTLY\s+([A-Za-z_][A-Za-z0-9_]*)\s+ON\s+([A-Za-z_][A-Za-z0-9_]*)\.([A-Za-z_][A-Za-z0-9_]*)`)
	dropConcurrentRe     = regexp.MustCompile(`(?is)^DROP\s+INDEX\s+CONCURRENTLY\s+(?:IF\s+EXISTS\s+)?([A-Za-z_][A-Za-z0-9_]*)\.([A-Za-z_][A-Za-z0-9_]*)\s*$`)
	concurrentCreateIfRe = regexp.MustCompile(`(?i)\bCREATE\s+(?:UNIQUE\s+)?INDEX\s+CONCURRENTLY\s+IF\s+NOT\s+EXISTS\b`)
)

func stripSQLComments(sqlText string) string {
	noBlock := sqlBlockCommentRe.ReplaceAllString(sqlText, " ")
	return sqlLineCommentRe.ReplaceAllString(noBlock, "")
}

func countSQLStatements(cleanSQL string) int {
	count := 0
	hasToken := false
	inSingleQuote := false
	dollarTag := ""

	for i := 0; i < len(cleanSQL); i++ {
		ch := cleanSQL[i]
		if dollarTag != "" {
			if strings.HasPrefix(cleanSQL[i:], dollarTag) {
				i += len(dollarTag) - 1
				dollarTag = ""
			}
			continue
		}
		if inSingleQuote {
			if ch == '\'' {
				if i+1 < len(cleanSQL) && cleanSQL[i+1] == '\'' {
					i++
				} else {
					inSingleQuote = false
				}
			}
			continue
		}
		if ch == '\'' {
			inSingleQuote = true
			hasToken = true
			continue
		}
		if ch == '$' {
			end := i + 1
			for end < len(cleanSQL) && (cleanSQL[end] == '_' || (cleanSQL[end] >= 'a' && cleanSQL[end] <= 'z') || (cleanSQL[end] >= 'A' && cleanSQL[end] <= 'Z') || (cleanSQL[end] >= '0' && cleanSQL[end] <= '9')) {
				end++
			}
			if end < len(cleanSQL) && cleanSQL[end] == '$' {
				dollarTag = cleanSQL[i : end+1]
				hasToken = true
				i = end
				continue
			}
		}
		if ch == ';' {
			if hasToken {
				count++
				hasToken = false
			}
			continue
		}
		if ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' {
			hasToken = true
		}
	}
	if hasToken {
		count++
	}
	return count
}

func analyzeMigration(version, upSQL, downSQL string) (*ConcurrentIndexSpec, error) {
	upClean := stripSQLComments(upSQL)
	downClean := stripSQLComments(downSQL)

	for _, match := range createIndexRe.FindAllStringSubmatch(upClean, -1) {
		if strings.TrimSpace(match[1]) == "" {
			return nil, fmt.Errorf("collab migration %q uses CREATE INDEX without CONCURRENTLY", version)
		}
	}
	for _, match := range dropIndexRe.FindAllStringSubmatch(downClean, -1) {
		if strings.TrimSpace(match[1]) == "" {
			return nil, fmt.Errorf("collab migration %q uses DROP INDEX without CONCURRENTLY", version)
		}
	}

	upConcurrent := concurrentIndexOpRe.MatchString(upClean)
	downConcurrent := concurrentIndexOpRe.MatchString(downClean)
	if !upConcurrent && !downConcurrent {
		return nil, nil
	}
	if !upConcurrent || !downConcurrent {
		return nil, fmt.Errorf("collab migration %q must pair a concurrent index up statement with a concurrent index down statement", version)
	}
	if concurrentCreateIfRe.MatchString(upClean) {
		return nil, fmt.Errorf("collab migration %q must create its concurrent index strictly without IF NOT EXISTS", version)
	}
	if countSQLStatements(upClean) != 1 || countSQLStatements(downClean) != 1 {
		return nil, fmt.Errorf("collab migration %q must contain exactly one statement per direction for CONCURRENTLY index DDL", version)
	}

	upNormalized := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(upClean), ";"))
	upMatch := createConcurrentRe.FindStringSubmatch(upNormalized)
	if upMatch == nil {
		return nil, fmt.Errorf("collab migration %q has an unparseable concurrent index up statement", version)
	}
	spec := ConcurrentIndexSpec{
		Unique: strings.TrimSpace(upMatch[1]) != "",
		Name:   upMatch[2],
		Schema: upMatch[3],
		Table:  upMatch[4],
	}
	if spec.Schema != SchemaName {
		return nil, fmt.Errorf("collab migration %q must create its index on schema %q, got %q", version, SchemaName, spec.Schema)
	}

	downNormalized := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(downClean), ";"))
	downMatch := dropConcurrentRe.FindStringSubmatch(downNormalized)
	if downMatch == nil {
		return nil, fmt.Errorf("collab migration %q has an unparseable concurrent index down statement", version)
	}
	if downMatch[1] != spec.Schema || downMatch[2] != spec.Name {
		return nil, fmt.Errorf("collab migration %q down statement targets %s.%s, want %s.%s", version, downMatch[1], downMatch[2], spec.Schema, spec.Name)
	}
	return &spec, nil
}
