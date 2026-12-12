package wikifs

import (
	"errors"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// Like the vendored OpenClaw query expander, keep identifiers intact and
	// split Han runs into overlapping pairs, dropping conversational fillers.
	queryRuns = regexp.MustCompile(`[\p{Han}]+|[\p{Latin}\pN_]+(?:[-.][\p{Latin}\pN_]+)*|[\pL\pN]+`)
	filler    = regexp.MustCompile(`为什么|怎么|什么|哪些|哪个|如何|是否|可以|现在|还有|会不会|[的了吗呢吧]`)
)

func queryTerms(query string) []string {
	query = strings.NewReplacer("之前", "前", "之后", "后").Replace(query)
	terms := []string{}
	seen := map[string]bool{}
	add := func(word string) {
		if len(terms) < 64 && !seen[word] {
			terms = append(terms, word)
			seen[word] = true
		}
	}
	for _, word := range queryRuns.FindAllString(filler.ReplaceAllString(query, " "), 64) {
		first, _ := utf8.DecodeRuneInString(word)
		if !unicode.Is(unicode.Han, first) {
			add(word)
			continue
		}
		runes := []rune(word)
		if len(runes) >= 2 {
			add(word)
		}
		for i := 1; i < len(runes) && len(terms) < 64; i++ {
			add(string(runes[i-1 : i+1]))
		}
	}
	if len(terms) == 0 {
		add(query)
	}
	return terms
}

func snippet(line string, offset int) string {
	const length = 200
	line = strings.TrimSpace(line)
	runes := []rune(line)
	if len(runes) <= length {
		return line
	}
	start := max(0, min(utf8.RuneCountInString(line[:min(offset, len(line))])-32, len(runes)-length))
	end := start + length
	text := string(runes[start:end])
	if start > 0 {
		text = "…" + text
	}
	if end < len(runes) {
		text += "…"
	}
	return text
}

// Rank by coverage across the page, then reward terms found together on a
// single line, especially in a heading or filename. Document frequency is
// calculated in this request only; there is no persistent search index.
func search(root, query string, limit int) ([]Hit, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil, errors.New("请输入要查找的内容")
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	list, _, err := pages(root)
	if err != nil {
		return nil, err
	}
	terms := queryTerms(query)
	type candidate struct {
		Hit
		found []bool
		score float64
	}
	counts := make([]int, len(terms))
	results := []candidate{}
	for _, page := range list {
		body, _, err := readPage(root, page.Path)
		if err != nil {
			continue
		}
		c := candidate{Hit: Hit{Path: page.Path}, found: make([]bool, len(terms))}
		scan := func(line string, number int) {
			line = strings.TrimSpace(line)
			if line == "" {
				return
			}
			lower := strings.ToLower(line)
			score, offset := 0.0, len(lower)
			for i, word := range terms {
				at := strings.Index(lower, word)
				if at < 0 {
					continue
				}
				if !c.found[i] {
					counts[i]++
					c.found[i] = true
					c.Matches++
				}
				offset = min(offset, at)
				score++
			}
			if score == 0 {
				return
			}
			if at := strings.Index(lower, query); at >= 0 {
				score += 2
				offset = at
			}
			if number == 0 || strings.HasPrefix(line, "#") {
				score *= 1.5
			}
			if score > c.score {
				c.score, c.Line, c.Snippet = score, number, snippet(line, offset)
			}
		}
		scan(page.Path, 0)
		number := 0
		for line := range strings.SplitSeq(body, "\n") {
			number++
			scan(line, number)
		}
		if c.Matches > 0 {
			results = append(results, c)
		}
	}
	for i, c := range results {
		for j, found := range c.found {
			if found {
				results[i].score += math.Log1p(float64(len(list))/float64(counts[j])) / 3
			}
		}
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].score > results[j].score })
	hits := []Hit{}
	for _, result := range results {
		// In a multi-term query keep the strongest matches, not a long tail
		// of pages sharing just one common word with the question.
		if len(hits) == limit || result.score*1.5 < results[0].score {
			break
		}
		hits = append(hits, result.Hit)
	}
	return hits, nil
}
