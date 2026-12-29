package renpy

import (
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// Record is one translated line. Prev is the line before it: the same words
// after another line may need another translation.
type Record struct {
	Who  string `json:"who,omitempty"`
	Prev string `json:"prev,omitempty"`
	EN   string `json:"en"`
	RU   string `json:"ru"`
	// Human marks a translation taken from a published Russian version.
	Human bool `json:"human,omitempty"`
}

// Memory is every line translated so far. It answers two questions: was this
// very line translated already, and which translated lines are most like it.
type Memory struct {
	mu      sync.RWMutex
	records []Record
	exact   map[[3]string]int
	loose   map[[2]string]int
	posting map[string][]int32
	length  []float64
}

// NewMemory returns an empty memory.
func NewMemory() *Memory {
	return &Memory{exact: map[[3]string]int{}, loose: map[[2]string]int{}, posting: map[string][]int32{}}
}

// LoadMemory reads a memory file; a missing file is an empty memory.
func LoadMemory(path string) (*Memory, error) {
	m := NewMemory()
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	var rs []Record
	if err := json.Unmarshal(raw, &rs); err != nil {
		return nil, err
	}
	for _, r := range rs {
		m.Add(r)
	}
	return m, nil
}

// Save writes the memory, replacing the file only when it is complete.
func (m *Memory) Save(path string) error {
	m.mu.RLock()
	raw, err := json.MarshalIndent(m.records, "", " ")
	m.mu.RUnlock()
	if err != nil {
		return err
	}
	return writeWhole(path, raw)
}

// Len is the number of lines remembered.
func (m *Memory) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.records)
}

// Add remembers a line; the first translation of a line is the one kept.
func (m *Memory) Add(r Record) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := [3]string{r.Who, r.Prev, r.EN}
	if _, ok := m.exact[key]; ok {
		return
	}
	i := len(m.records)
	m.records = append(m.records, r)
	m.exact[key] = i
	if _, ok := m.loose[[2]string{r.Who, r.EN}]; !ok {
		m.loose[[2]string{r.Who, r.EN}] = i
	}
	ws := unique(words(r.EN))
	for _, w := range ws {
		m.posting[w] = append(m.posting[w], int32(i))
	}
	m.length = append(m.length, float64(len(ws)))
}

// looseWords is how long a line must be to mean the same after any other line.
const looseWords = 5

// Known returns the translation of exactly this line, if there is one.
func (m *Memory) Known(who, prev, en string) (Record, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if i, ok := m.exact[[3]string{who, prev, en}]; ok {
		return m.records[i], true
	}
	if i, ok := m.loose[[2]string{who, en}]; ok && len(words(en)) >= looseWords {
		return m.records[i], true
	}
	return Record{}, false
}

// Similar returns up to limit translated lines closest to any of the lines
// asked about, best first. Closeness is the share of a line's rare words that
// the other line has too, so lines sharing only "the" and "you" do not match.
func (m *Memory) Similar(lines []string, limit int) []Record {
	const least = 0.3
	m.mu.RLock()
	defer m.mu.RUnlock()
	total := float64(len(m.records))
	best := map[int32]float64{}
	for _, l := range lines {
		ws := unique(words(l))
		score := map[int32]float64{}
		sum := 0.0
		for _, w := range ws {
			ps := m.posting[w]
			idf := math.Log(1 + total/(1+float64(len(ps))))
			if len(ps) == 0 {
				// A word never seen says little about how close a line is.
				idf /= 2
			}
			sum += idf
			if len(ps) > 3000 {
				continue
			}
			for _, i := range ps {
				score[i] += idf
			}
		}
		if len(ws) < 2 {
			continue
		}
		for i, s := range score {
			s = s / sum * (2 * float64(len(ws)) / (float64(len(ws)) + math.Max(float64(len(ws)), m.length[i])))
			if s >= least && s > best[i] {
				best[i] = s
			}
		}
	}
	ids := make([]int32, 0, len(best))
	for i := range best {
		ids = append(ids, i)
	}
	sort.Slice(ids, func(a, b int) bool {
		if best[ids[a]] != best[ids[b]] {
			return best[ids[a]] > best[ids[b]]
		}
		return ids[a] < ids[b]
	})
	var out []Record
	seen := map[string]bool{}
	for _, i := range ids {
		r := m.records[i]
		if len(out) == limit {
			break
		}
		if !seen[r.EN] {
			seen[r.EN] = true
			out = append(out, r)
		}
	}
	return out
}

// With returns up to limit lines that contain a word or phrase.
func (m *Memory) With(phrase string, limit int) []Record {
	ws := words(phrase)
	if len(ws) == 0 {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Record
	for _, i := range m.posting[ws[0]] {
		if r := m.records[i]; strings.Contains(r.EN, phrase) && len([]rune(r.EN)) < 160 {
			if out = append(out, r); len(out) == limit {
				break
			}
		}
	}
	return out
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(plain(s)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\''
	})
}

func unique(ws []string) []string {
	seen := map[string]bool{}
	out := ws[:0:0]
	for _, w := range ws {
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

func writeWhole(path string, raw []byte) error {
	if err := os.WriteFile(path+".tmp", raw, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
