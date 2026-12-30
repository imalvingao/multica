package collabv1

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// MaxQueryTextChars bounds the optional q text search parameter after
// trimming, counted in Unicode code points.
const MaxQueryTextChars = 128

// ParseQ parses the optional q query parameter of list endpoints. The boolean
// reports whether q was present at all, which callers use to distinguish the
// legacy unpaginated mode from an explicit empty search.
func ParseQ(r *http.Request) (string, bool, *Error) {
	return ParseQValues(r.URL.Query())
}

// ParseQValues parses q from url.Values with the C1 rules: optional single
// string, trimmed, at most MaxQueryTextChars Unicode characters.
func ParseQValues(values url.Values) (string, bool, *Error) {
	vals, ok := values["q"]
	if !ok {
		return "", false, nil
	}
	if len(vals) != 1 {
		return "", false, ErrInvalidField("q", "q must be a single string")
	}
	q := strings.TrimSpace(vals[0])
	if utf8.RuneCountInString(q) > MaxQueryTextChars {
		return "", false, ErrInvalidField("q", fmt.Sprintf("q must be at most %d characters", MaxQueryTextChars))
	}
	return q, true, nil
}

// IsCompleteUUID reports whether q is a complete UUID string. Complete UUIDs
// search by exact identifier match only; other text searches by
// case-insensitive literal substring, including identifier fragments.
func IsCompleteUUID(q string) bool {
	return ValidUUID(strings.TrimSpace(q))
}

// MatchQueryText applies the C1 q matching rule to one record: an empty q
// matches everything; a complete UUID matches only the identifier; any other
// text matches a case-insensitive literal substring of the identifier or any
// of the supplied display fields.
func MatchQueryText(q, id string, fields ...string) bool {
	if q == "" {
		return true
	}
	if IsCompleteUUID(q) {
		return strings.EqualFold(id, strings.TrimSpace(q))
	}
	needle := strings.ToLower(q)
	if strings.Contains(strings.ToLower(id), needle) {
		return true
	}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), needle) {
			return true
		}
	}
	return false
}

// matchesFilterIDs reports whether id is in the optional batch ID filter.
// An empty filter matches every record.
func matchesFilterIDs(ids []string, id string) bool {
	if len(ids) == 0 {
		return true
	}
	for _, want := range ids {
		if strings.EqualFold(strings.TrimSpace(want), id) {
			return true
		}
	}
	return false
}

// appendIDCondition appends the optional batch ID predicate to a SQL list
// query. Callers pass only canonical UUIDs from internal lookups.
func appendIDCondition(sb *strings.Builder, ids []string, args *[]any, next *int) {
	if len(ids) == 0 {
		return
	}
	sb.WriteString(fmt.Sprintf(" AND id = ANY($%d::uuid[])", *next))
	*args = append(*args, ids)
	*next++
}

// escapeLikeText escapes LIKE wildcards and the escape character for a literal
// substring pattern.
func escapeLikeText(q string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return strings.ToLower(replacer.Replace(q))
}

// appendQCondition appends the SQL predicate for the C1 q rule to sb. idColumn
// is the UUID identifier column; columns are display column expressions. All
// values are bound as parameters and LIKE wildcards are escaped.
func appendQCondition(sb *strings.Builder, idColumn string, columns []string, q string, args *[]any, next *int) {
	if q == "" {
		return
	}
	if IsCompleteUUID(q) {
		sb.WriteString(fmt.Sprintf(" AND %s = $%d::uuid", idColumn, *next))
		*args = append(*args, strings.ToLower(strings.TrimSpace(q)))
		*next++
		return
	}
	*args = append(*args, "%"+escapeLikeText(q)+"%")
	idx := *next
	*next++
	conds := make([]string, 0, len(columns)+1)
	conds = append(conds, fmt.Sprintf("%s::text ILIKE $%d ESCAPE '\\'", idColumn, idx))
	for _, col := range columns {
		conds = append(conds, fmt.Sprintf("%s ILIKE $%d ESCAPE '\\'", col, idx))
	}
	sb.WriteString(" AND (" + strings.Join(conds, " OR ") + ")")
}

// addQToBuilder appends the C1 q predicate to a queryBuilder.
func addQToBuilder(b *queryBuilder, idColumn string, columns []string, q string) {
	if q == "" {
		return
	}
	if IsCompleteUUID(q) {
		b.add(idColumn+" = $%d::uuid", strings.ToLower(strings.TrimSpace(q)))
		return
	}
	b.args = append(b.args, "%"+escapeLikeText(q)+"%")
	idx := len(b.args)
	conds := make([]string, 0, len(columns)+1)
	conds = append(conds, fmt.Sprintf("%s::text ILIKE $%d ESCAPE '\\'", idColumn, idx))
	for _, col := range columns {
		conds = append(conds, fmt.Sprintf("%s ILIKE $%d ESCAPE '\\'", col, idx))
	}
	b.conds = append(b.conds, "("+strings.Join(conds, " OR ")+")")
}

// paginateAscending slices items already ordered by (sortKey ASC, id ASC)
// using the opaque cursor page. The cursor points at the last returned item.
func paginateAscending[T any](items []T, sortKey func(T) string, idOf func(T) string, page Page, r *http.Request) ([]T, string) {
	start := 0
	for start < len(items) && page.AfterKey != "" {
		it := items[start]
		key := sortKey(it)
		if key < page.AfterKey || (key == page.AfterKey && idOf(it) <= page.AfterID) {
			start++
			continue
		}
		break
	}
	if page.Limit <= 0 || start >= len(items) {
		return items[start:], ""
	}
	end := start + page.Limit
	nextCursor := ""
	if end < len(items) {
		nextCursor = EncodeCursor(r, sortKey(items[end-1]), idOf(items[end-1]))
	} else {
		end = len(items)
	}
	return items[start:end], nextCursor
}
