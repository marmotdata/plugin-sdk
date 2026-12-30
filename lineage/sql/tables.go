package sql

import (
	"slices"
	"strings"
)

// Tables is a set of sources prepared once to extract many statements from, such as every view of a database. Make one with PrepareTables. It is safe for concurrent use.
type Tables struct {
	sources []ExtractSource
	// byWord lists sources by the first word of their name.
	byWord map[string][]int
	// places are the databases and schemas of the sources, each pair once.
	places []place
}

type place struct{ database, schema string }

// PrepareTables indexes sources, so that Extract gives the parser only the tables a statement can mean and its time does not grow with the database. The columns of the sources must not change afterwards.
func PrepareTables(sources []ExtractSource) *Tables {
	t := &Tables{sources: slices.Clone(sources), byWord: make(map[string][]int, len(sources))}
	seen := map[place]bool{}
	for i, src := range t.sources {
		word := firstWord(fold(src.Table))
		t.byWord[word] = append(t.byWord[word], i)
		if p := (place{src.Database, src.Schema}); !seen[p] {
			seen[p] = true
			t.places = append(t.places, p)
		}
	}
	return t
}

// namedIn gives the sources whose name stands anywhere in the SQL, in the order they were given, and the folded text they were looked up in, empty if they are all of them. A column can have the row of another table as its type, so the types of the found ones are read too. A name in a string or a comment counts: a table too many does no harm and one too few loses an edge.
func (t *Tables) namedIn(sql string) ([]ExtractSource, string) {
	text := fold(sql)
	if strings.Contains(text, `u&"`) {
		// A name written with Unicode escapes can't be found, so everything is given.
		return t.sources, ""
	}
	var found []int
	var all strings.Builder
	taken := map[int]bool{}
	for next := text; next != ""; {
		all.WriteString(next)
		all.WriteByte('\n')
		var types strings.Builder
		seen := map[string]bool{}
		eachWord(next, func(word string) {
			at := t.byWord[word]
			if len(at) == 0 || seen[word] {
				return
			}
			seen[word] = true
			for _, i := range at {
				if taken[i] || !mentions(next, t.sources[i].Table) {
					continue
				}
				taken[i] = true
				found = append(found, i)
				for _, columnType := range t.sources[i].Columns {
					types.WriteString(fold(columnType))
					types.WriteByte('\n')
				}
			}
		})
		next = types.String()
	}
	// A name of signs alone has no word to be found by.
	for _, i := range t.byWord[""] {
		if !taken[i] {
			found = append(found, i)
		}
	}
	slices.Sort(found)
	sources := make([]ExtractSource, len(found))
	for i, at := range found {
		sources[i] = t.sources[at]
	}
	return sources, all.String()
}

// mentions reports whether the folded text can hold the name. An empty text is one nothing was looked up in, and a name with a quote in it is written with that quote doubled or escaped, so it always can.
func mentions(text, name string) bool {
	return text == "" || strings.ContainsAny(name, "\"`[]\\") || strings.Contains(text, fold(name))
}

func isWordByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c >= 0x80
}

// eachWord calls each for every run of letters, digits and underscores in the folded text.
func eachWord(text string, each func(string)) {
	start := -1
	for i := 0; i <= len(text); i++ {
		if i < len(text) && isWordByte(text[i]) {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			each(text[start:i])
			start = -1
		}
	}
}

func firstWord(text string) string {
	start := 0
	for start < len(text) && !isWordByte(text[start]) {
		start++
	}
	end := start
	for end < len(text) && isWordByte(text[end]) {
		end++
	}
	return text[start:end]
}
