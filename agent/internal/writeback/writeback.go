// Package writeback writes one graph edit back into the source text an
// imported pipeline was read from (#97): the topic of a Kafka stage changed,
// a Kafka destination inserted after the last one, or a stage deleted.
//
// It is a pure transform over bytes. The caller hands it the file's text and
// the parser of its language, and gets back the new text and that text
// mapped, or a *Refusal saying why the edit is not written back. It reads no
// file, stages nothing, starts no process of its own and never runs the
// user's code: the only program that runs is the parser the caller passed,
// and the Go check below type-checks in this process without building or
// importing anything. From the agent it imports only internal/mapping,
// internal/parser and internal/pipeline (source_test.go).
//
// Nothing is written back on a guess. The parsers do not say where a topic's
// literal is, so every candidate is tried in turn, and every new text is
// parsed and mapped again and must read back as exactly the wanted change,
// with every byte outside the change as it was (check). What a reparse cannot
// see is refused before it: a statement that is not alone on its lines, a
// TypeScript statement that is the body of an if, loop or label without
// braces (the probe), a TypeScript delete that would join the lines around
// it, and a Go delete that would leave a variable or an import unused.
package writeback

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"go/types"
	"regexp"
	"sort"
	"strings"

	"github.com/zssvaidar/kpv/agent/internal/mapping"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

// Action is what an edit does to the graph.
type Action string

// The three actions.
const (
	// ActionEdit changes a stage's settings; only the topic can change.
	ActionEdit Action = "edit"
	// ActionInsert adds a Kafka destination after the last one in the file.
	ActionInsert Action = "insert"
	// ActionDelete removes a stage.
	ActionDelete Action = "delete"
)

// Edit is one graph edit to write back.
type Edit struct {
	Action Action
	// BlockID is the mapped block an edit or a delete is about; an insert
	// does not read it.
	BlockID string
	// Type is the step type an insert wants; only kafkaDestination.
	Type string
	// Wanted is the block's settings after an edit or an insert, without id
	// and type.
	Wanted map[string]any
}

// Result is a written-back edit.
type Result struct {
	// Source is the new text; the same bytes as the input when nothing
	// changed. It never shares memory with the input.
	Source []byte
	// Mapped is Source mapped.
	Mapped *pipeline.MappedPipeline
	// Changed is false when the edit asked for what the text already says.
	Changed bool
}

// Reason is why an edit is not written back: a fixed set of words.
type Reason string

// The reasons.
const (
	// ReasonUnparseable is a file that does not parse as it is now.
	ReasonUnparseable Reason = "unparseable"
	// ReasonUnknownBlock is a block id the file's mapping does not hold.
	ReasonUnknownBlock Reason = "unknownBlock"
	// ReasonOpaqueBlock is a block the tool cannot read, which is never
	// rewritten.
	ReasonOpaqueBlock Reason = "opaqueBlock"
	// ReasonSetting is a change to another setting than the topic.
	ReasonSetting Reason = "setting"
	// ReasonTopic is a topic Kafka does not accept.
	ReasonTopic Reason = "topic"
	// ReasonLiteral is a topic that is not a plain literal which can be
	// replaced.
	ReasonLiteral Reason = "literal"
	// ReasonStepType is a step type that is not written back.
	ReasonStepType Reason = "stepType"
	// ReasonNothingToCopy is an insert into a file with no Kafka
	// destination to copy.
	ReasonNothingToCopy Reason = "nothingToCopy"
	// ReasonPlacement is a statement that is not alone on its lines, or is
	// a body without braces.
	ReasonPlacement Reason = "placement"
	// ReasonGoSource is a Go Kafka source, whose statement also creates the
	// client, so it is not deleted.
	ReasonGoSource Reason = "goSource"
	// ReasonUnused is a Go delete that would leave a variable or an import
	// unused, so the rest of the file would no longer compile.
	ReasonUnused Reason = "unused"
	// ReasonMapsBack is a new text that does not read back as the wanted
	// change.
	ReasonMapsBack Reason = "mapsBack"
)

// Refusal is an edit that is not written back.
type Refusal struct {
	Reason Reason
	// Message is one sentence for a person. It may name a setting or a
	// block id, never a line of the file.
	Message string
	// Mapped is the new text mapped, set when it was parsed but did not map
	// back as wanted.
	Mapped *pipeline.MappedPipeline
}

func (r *Refusal) Error() string {
	return "write-back refused (" + string(r.Reason) + "): " + r.Message
}

func refuse(reason Reason, format string, args ...any) *Refusal {
	return &Refusal{Reason: reason, Message: fmt.Sprintf(format, args...)}
}

// The topic rule, schema/pipeline.schema.json $defs/kafkaTopic; a test holds
// the two equal.
const (
	topicPattern   = `^[A-Za-z0-9._-]+$`
	topicMinLength = 1
	topicMaxLength = 249
)

var topicRule = regexp.MustCompile(topicPattern)

// maxCandidates is the most literals an edit tries.
const maxCandidates = 16

const (
	kafkaSource      = string(parser.ParserStageTypeKafkaSource)
	kafkaDestination = string(parser.ParserStageTypeKafkaDestination)
)

// quotes are the characters a topic literal can be quoted with, per language.
var quotes = map[pipeline.Language]string{
	pipeline.LanguagePython:     `'"`,
	pipeline.LanguageTypescript: `'"`,
	pipeline.LanguageGo:         "\"`",
}

// Apply writes edit back into source, the text of one file in language,
// parsed with p. A refusal is a *Refusal. A parser that could not run, or a
// result that cannot be mapped, is not a refusal: its error is answered. The
// input slice is never changed.
func Apply(ctx context.Context, p *parser.Parser, language pipeline.Language, source []byte, edit Edit) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, known := quotes[language]; !known {
		return nil, fmt.Errorf("writeback: %q is not a language a source is written back in", language)
	}
	w := &writer{ctx: ctx, parser: p, language: language, source: bytes.Clone(source)}
	mapped, entries, parsed, err := w.read(w.source)
	if err != nil {
		return nil, err
	}
	if !parsed {
		return nil, refuse(ReasonUnparseable, "The file does not parse as it is now, so nothing is written back to it.")
	}
	w.mapped, w.entries = mapped, entries
	switch edit.Action {
	case ActionEdit:
		return w.edit(edit)
	case ActionInsert:
		return w.insert(edit)
	case ActionDelete:
		return w.remove(edit)
	}
	return nil, fmt.Errorf("writeback: %q is not an action", edit.Action)
}

// writer is one Apply: the original text, its own copy, and what it maps to.
type writer struct {
	ctx      context.Context
	parser   *parser.Parser
	language pipeline.Language
	source   []byte
	mapped   *pipeline.MappedPipeline
	entries  []entry
}

// entry is one mapped block as the check compares it.
type entry struct {
	id, kind   string
	settings   map[string]any
	text       string
	start, end int
}

func (e entry) opaque() bool { return e.kind == mapping.UnsupportedCode }

// read parses and maps text. parsed is false when the parser read it and
// refused it.
func (w *writer) read(text []byte) (*pipeline.MappedPipeline, []entry, bool, error) {
	if err := w.ctx.Err(); err != nil {
		return nil, nil, false, err
	}
	result, err := w.parser.Parse(w.ctx, text)
	if err != nil {
		return nil, nil, false, err
	}
	mapped, err := mapping.Map(result, text, w.language)
	if err != nil {
		return nil, nil, false, err
	}
	if result.Status != parser.ParserStatusParsed {
		return mapped, nil, false, nil
	}
	entries, err := entriesOf(mapped)
	if err != nil {
		return nil, nil, false, err
	}
	return mapped, entries, true, nil
}

// entriesOf is a mapped pipeline's blocks as entries.
func entriesOf(mapped *pipeline.MappedPipeline) ([]entry, error) {
	out := make([]entry, 0, len(mapped.Blocks))
	for _, block := range mapped.Blocks {
		encoded, err := json.Marshal(block.Block)
		if err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(encoded))
		decoder.UseNumber()
		object := map[string]any{}
		if err := decoder.Decode(&object); err != nil {
			return nil, err
		}
		found := entry{start: block.Range.Start, end: block.Range.End}
		found.id, _ = object["id"].(string)
		found.kind, _ = object["type"].(string)
		if found.opaque() {
			found.text, _ = object["sourceText"].(string)
		} else {
			delete(object, "id")
			delete(object, "type")
			found.settings = object
		}
		out = append(out, found)
	}
	return out, nil
}

// target is the typed block an edit or a delete is about, and its index.
func (w *writer) target(blockID string) (int, *Refusal) {
	for index, found := range w.entries {
		if found.id != blockID || blockID == "" {
			continue
		}
		switch {
		case found.opaque():
			return 0, refuse(ReasonOpaqueBlock, "Block %s is code the tool cannot read, so it is never rewritten.", blockID)
		case found.kind != kafkaSource && found.kind != kafkaDestination:
			return 0, refuse(ReasonStepType, "Block %s is a %s step, which is not written back.", blockID, found.kind)
		}
		return index, nil
	}
	return 0, refuse(ReasonUnknownBlock, "The file holds no block %s as it reads now.", blockID)
}

// wantedTopic is the topic in wanted, or the refusal saying it is no topic.
func wantedTopic(wanted map[string]any) (string, *Refusal) {
	topic, ok := wanted["topic"].(string)
	if !ok || len(topic) < topicMinLength || len(topic) > topicMaxLength || !topicRule.MatchString(topic) {
		return "", refuse(ReasonTopic, "The topic is not one Kafka accepts: 1 to 249 letters, digits, dots, underscores or hyphens.")
	}
	return topic, nil
}

// sameSettings refuses any key but topic that wanted changes, adds or
// leaves out against have.
func sameSettings(have, wanted map[string]any, blockID string) *Refusal {
	keys := map[string]bool{}
	for key := range have {
		keys[key] = true
	}
	for key := range wanted {
		keys[key] = true
	}
	sorted := make([]string, 0, len(keys))
	for key := range keys {
		sorted = append(sorted, key)
	}
	sort.Strings(sorted)
	for _, key := range sorted {
		if key == "topic" {
			continue
		}
		before, had := have[key]
		after, has := wanted[key]
		if had != has || !sameValue(before, after) {
			return refuse(ReasonSetting, "The setting %s cannot be written back; only the topic of block %s can change.", key, blockID)
		}
	}
	return nil
}

// sameValue compares two settings as JSON.
func sameValue(one, other any) bool {
	a, errA := json.Marshal(one)
	b, errB := json.Marshal(other)
	return errA == nil && errB == nil && bytes.Equal(a, b)
}

// candidates are the offsets, in region, of each quote + topic + the same
// quote, for the language's quotes, in source order and at most
// maxCandidates.
func (w *writer) candidates(region []byte, topic string) []int {
	var out []int
	if topic == "" {
		return out
	}
	for index := 0; index < len(region) && len(out) < maxCandidates; index++ {
		quote := region[index]
		if strings.IndexByte(quotes[w.language], quote) < 0 {
			continue
		}
		closing := index + 1 + len(topic)
		if closing < len(region) && string(region[index+1:closing]) == topic && region[closing] == quote {
			out = append(out, index)
		}
	}
	return out
}

// splice is text with text[start:end] replaced by with, in a new slice.
func splice(text []byte, start, end int, with []byte) []byte {
	out := make([]byte, 0, len(text)-(end-start)+len(with))
	out = append(out, text[:start]...)
	out = append(out, with...)
	return append(out, text[end:]...)
}

// renumber gives entries the ids the mapping gives blocks in that order: the
// type and its ordinal among the blocks of that type.
func renumber(entries []entry) []entry {
	counts := map[string]int{}
	for index := range entries {
		counts[entries[index].kind]++
		entries[index].id = fmt.Sprintf("%s-%d", entries[index].kind, counts[entries[index].kind])
	}
	return entries
}

// copied is a deep enough copy of entries for an expectation to change.
func copied(entries []entry) []entry {
	out := make([]entry, len(entries))
	for index, found := range entries {
		out[index] = found
		if found.settings != nil {
			out[index].settings = make(map[string]any, len(found.settings))
			for key, value := range found.settings {
				out[index].settings[key] = value
			}
		}
	}
	return out
}

// change is where a new text differs from the original: the original's
// bytes [start, end) became length bytes.
type change struct{ start, end, length int }

// check parses and maps a new text and answers it when it reads back as one
// of the expected block lists exactly and is the original outside the
// change. A text that parsed and does not read back answers its mapping as
// failed; a parser that could not run answers its error.
func (w *writer) check(text []byte, at change, expected ...[]entry) (*Result, *pipeline.MappedPipeline, error) {
	if len(text) > parser.MaxSource {
		return nil, nil, refuse(ReasonMapsBack, "The new text would be larger than the 1 MiB a source file may be, so it is not written back.")
	}
	if !bytes.Equal(text[:at.start], w.source[:at.start]) || !bytes.Equal(text[at.start+at.length:], w.source[at.end:]) {
		return nil, nil, nil
	}
	mapped, entries, parsed, err := w.read(text)
	if err != nil {
		return nil, nil, err
	}
	if !parsed {
		return nil, mapped, nil
	}
	for _, want := range expected {
		if sameEntries(entries, want) {
			return &Result{Source: text, Mapped: mapped, Changed: true}, nil, nil
		}
	}
	return nil, mapped, nil
}

func sameEntries(got, want []entry) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		a, b := got[index], want[index]
		if a.id != b.id || a.kind != b.kind || a.start != b.start || a.end != b.end || a.text != b.text ||
			(a.settings == nil) != (b.settings == nil) || (a.settings != nil && !sameValue(a.settings, b.settings)) {
			return false
		}
	}
	return true
}

// mapsBack is the refusal of a new text that did not read back.
func mapsBack(mapped *pipeline.MappedPipeline, blockID string) *Refusal {
	refusal := refuse(ReasonMapsBack, "The new text does not read back as the change to block %s, so it is not written back.", blockID)
	refusal.Mapped = mapped
	return refusal
}

// edit changes the topic of one stage.
func (w *writer) edit(edit Edit) (*Result, error) {
	index, refusal := w.target(edit.BlockID)
	if refusal != nil {
		return nil, refusal
	}
	target := w.entries[index]
	if refusal := sameSettings(target.settings, edit.Wanted, edit.BlockID); refusal != nil {
		return nil, refusal
	}
	topic, refusal := wantedTopic(edit.Wanted)
	if refusal != nil {
		return nil, refusal
	}
	current, _ := target.settings["topic"].(string)
	if topic == current {
		return &Result{Source: bytes.Clone(w.source), Mapped: w.mapped, Changed: false}, nil
	}
	delta := len(topic) - len(current)
	var failed *pipeline.MappedPipeline
	for _, offset := range w.candidates(w.source[target.start:target.end], current) {
		literal := target.start + offset + 1
		at := change{start: literal, end: literal + len(current), length: len(topic)}
		expected := copied(w.entries)
		for position := range expected {
			expected[position].start = shifted(expected[position].start, at.start, delta)
			expected[position].end = shifted(expected[position].end, at.start, delta)
		}
		expected[index].settings["topic"] = topic
		result, mapped, err := w.check(splice(w.source, at.start, at.end, []byte(topic)), at, expected)
		if err != nil || result != nil {
			return result, err
		}
		if mapped != nil {
			failed = mapped
		}
	}
	refusal = refuse(ReasonLiteral, "The topic of block %s is not a plain literal that can be replaced.", edit.BlockID)
	refusal.Mapped = failed
	return nil, refusal
}

// shifted is offset after a change at start of delta bytes: an offset up to
// the change stays, one past it moves.
func shifted(offset, start, delta int) int {
	if offset <= start {
		return offset
	}
	return offset + delta
}

// insert adds a Kafka destination right after the last one, copying its
// statement with the wanted topic.
func (w *writer) insert(edit Edit) (*Result, error) {
	if edit.Type != kafkaDestination {
		return nil, refuse(ReasonStepType, "A %s step is not written back; only a Kafka destination is inserted.", edit.Type)
	}
	for key := range edit.Wanted {
		if key != "topic" {
			return nil, refuse(ReasonSetting, "The setting %s cannot be written back; a new Kafka destination takes only its topic.", key)
		}
	}
	topic, refusal := wantedTopic(edit.Wanted)
	if refusal != nil {
		return nil, refusal
	}
	index := -1
	for position, found := range w.entries {
		if found.kind == kafkaDestination {
			index = position
		}
	}
	if index < 0 {
		return nil, refuse(ReasonNothingToCopy, "The file holds no Kafka destination to copy, so a new one is not written.")
	}
	copiedFrom := w.entries[index]
	indent, newline, alone := w.lines(copiedFrom.start, copiedFrom.end)
	if !alone {
		return nil, refuse(ReasonPlacement, "Block %s is not alone on its lines, so it is not copied.", copiedFrom.id)
	}
	if refusal, err := w.probe(copiedFrom); refusal != nil || err != nil {
		return nil, orError(refusal, err)
	}
	statement := w.source[copiedFrom.start:copiedFrom.end]
	current, _ := copiedFrom.settings["topic"].(string)
	var failed *pipeline.MappedPipeline
	for _, offset := range w.candidates(statement, current) {
		duplicate := splice(statement, offset+1, offset+1+len(current), []byte(topic))
		inserted := make([]byte, 0, len(newline)+len(indent)+len(duplicate))
		inserted = append(append(append(inserted, newline...), indent...), duplicate...)
		at := change{start: copiedFrom.end, end: copiedFrom.end, length: len(inserted)}
		expected := make([]entry, 0, len(w.entries)+1)
		for position, found := range copied(w.entries) {
			if position > index {
				found.start, found.end = found.start+len(inserted), found.end+len(inserted)
			}
			expected = append(expected, found)
			if position == index {
				added := copied([]entry{copiedFrom})[0]
				added.settings["topic"] = topic
				added.start = copiedFrom.end + len(newline) + len(indent)
				added.end = copiedFrom.end + len(inserted)
				expected = append(expected, added)
			}
		}
		result, mapped, err := w.check(splice(w.source, at.start, at.end, inserted), at, renumber(expected))
		if err != nil || result != nil {
			return result, err
		}
		if mapped != nil {
			failed = mapped
		}
	}
	refusal = refuse(ReasonLiteral, "The topic of block %s is not a plain literal that can be replaced in its copy.", copiedFrom.id)
	refusal.Mapped = failed
	return nil, refusal
}

// orError is the refusal when there is one, else err.
func orError(refusal *Refusal, err error) error {
	if refusal != nil {
		return refusal
	}
	return err
}

// lines answers whether source[start:end] is alone on its lines (only
// spaces, tabs, form feeds or vertical tabs before it on its first line and
// after it on its last; a byte-order mark at the top of the file is not part
// of the first line), the indentation before it, and the newline after it:
// the file's own at that place, or, at the end of a file with no final
// newline, the file's first newline ("\n" when it has none).
func (w *writer) lines(start, end int) (indent, newline []byte, alone bool) {
	source := w.source
	first := start
	for first > 0 && source[first-1] != '\n' {
		first--
	}
	if first == 0 && bytes.HasPrefix(source, bom) && start >= len(bom) {
		first = len(bom)
	}
	if !blank(source[first:start]) {
		return nil, nil, false
	}
	last := end
	for last < len(source) && isBlank(source[last]) {
		last++
	}
	switch {
	case last == len(source):
		newline = []byte("\n")
		if at := bytes.IndexByte(source, '\n'); at > 0 && source[at-1] == '\r' {
			newline = []byte("\r\n")
		}
	case source[last] == '\n':
		newline = []byte("\n")
	case source[last] == '\r' && last+1 < len(source) && source[last+1] == '\n':
		newline = []byte("\r\n")
	default:
		return nil, nil, false
	}
	return source[first:start], newline, true
}

var bom = []byte("\ufeff")

func isBlank(b byte) bool { return b == ' ' || b == '\t' || b == '\f' || b == '\v' }

func blank(text []byte) bool {
	for _, b := range text {
		if !isBlank(b) {
			return false
		}
	}
	return true
}

// probe refuses a TypeScript statement that is the body of an if, a loop or
// a label without braces: a declaration is not allowed as such a body, so
// the text with one put at the statement's start does not parse. The
// original parsed, so a probe that does not is this and nothing else. Other
// languages need no probe.
func (w *writer) probe(target entry) (*Refusal, error) {
	if w.language != pipeline.LanguageTypescript {
		return nil, nil
	}
	name := "kpvProbe"
	for number := 0; bytes.Contains(w.source, []byte(name)); number++ {
		name = fmt.Sprintf("kpvProbe%d", number)
	}
	probe := splice(w.source, target.start, target.start, []byte("const "+name+" = 0; "))
	if len(probe) > parser.MaxSource {
		return refuse(ReasonPlacement, "Block %s could not be checked for braces in a file this large.", target.id), nil
	}
	_, _, parsed, err := w.read(probe)
	if err != nil {
		return nil, err
	}
	if !parsed {
		return refuse(ReasonPlacement, "Block %s is the body of a statement without braces, so it is not copied or removed.", target.id), nil
	}
	return nil, nil
}

// remove deletes one stage: exactly its bytes go, and the whitespace around
// it stays.
func (w *writer) remove(edit Edit) (*Result, error) {
	index, refusal := w.target(edit.BlockID)
	if refusal != nil {
		return nil, refusal
	}
	target := w.entries[index]
	if w.language == pipeline.LanguageGo && target.kind == kafkaSource {
		return nil, refuse(ReasonGoSource, "Block %s also creates the Kafka client in Go, so it is not removed.", edit.BlockID)
	}
	if refusal, err := w.probe(target); refusal != nil || err != nil {
		return nil, orError(refusal, err)
	}
	text := splice(w.source, target.start, target.end, nil)
	if w.language == pipeline.LanguageTypescript && joins(text, target.start) {
		return nil, refuse(ReasonPlacement, "Removing block %s would join the statements around it.", edit.BlockID)
	}
	if w.language == pipeline.LanguageGo && leavesUnused(w.source, text) {
		return nil, refuse(ReasonUnused, "Removing block %s would leave a variable or an import unused, so the Go file would no longer compile.", edit.BlockID)
	}
	removed := target.end - target.start
	moved := func(entries []entry, from int) []entry {
		for position := from; position < len(entries); position++ {
			entries[position].start -= removed
			entries[position].end -= removed
		}
		return entries
	}
	apart := copied(w.entries)
	apart = moved(append(apart[:index:index], apart[index+1:]...), index)
	expected := [][]entry{renumber(apart)}
	if index > 0 && index+1 < len(w.entries) && w.entries[index-1].opaque() && w.entries[index+1].opaque() {
		before, after := w.entries[index-1], w.entries[index+1]
		merged := copied(w.entries)
		joined := entry{
			kind: mapping.UnsupportedCode, start: before.start, end: after.end - removed,
			text: string(w.source[before.start:target.start]) + string(w.source[target.end:after.end]),
		}
		rest := moved(append([]entry{}, merged[index+2:]...), 0)
		merged = append(append(merged[:index-1:index-1], joined), rest...)
		expected = append(expected, renumber(merged))
	}
	result, mapped, err := w.check(text, change{start: target.start, end: target.end, length: 0}, expected...)
	if err != nil || result != nil {
		return result, err
	}
	return nil, mapsBack(mapped, edit.BlockID)
}

// joins reports whether, in a TypeScript text a statement was removed from
// at start, the next character after whitespace and comments could continue
// the statement before it: with the removed statement's own semicolon gone,
// the two lines around it could read as one.
func joins(text []byte, start int) bool {
	at := start
	for at < len(text) {
		switch {
		case isSpace(text[at:]) > 0:
			at += isSpace(text[at:])
		case bytes.HasPrefix(text[at:], []byte("//")):
			end := bytes.IndexByte(text[at:], '\n')
			if end < 0 {
				return false
			}
			at += end
		case bytes.HasPrefix(text[at:], []byte("/*")):
			end := bytes.Index(text[at+2:], []byte("*/"))
			if end < 0 {
				return false
			}
			at += end + 4
		default:
			return strings.IndexByte("([`+-/", text[at]) >= 0
		}
	}
	return false
}

// isSpace is the width of the whitespace or line terminator text starts
// with, as JavaScript reads it, or 0.
func isSpace(text []byte) int {
	switch text[0] {
	case ' ', '\t', '\n', '\r', '\f', '\v':
		return 1
	}
	for _, space := range []string{"\u00a0", "\ufeff", "\u2028", "\u2029", "\u1680", "\u202f", "\u205f", "\u3000"} {
		if bytes.HasPrefix(text, []byte(space)) {
			return len(space)
		}
	}
	for r := '\u2000'; r <= '\u200a'; r++ {
		if bytes.HasPrefix(text, []byte(string(r))) {
			return len(string(r))
		}
	}
	return 0
}

// leavesUnused reports whether the Go text after has a soft type error —
// declared and not used, imported and not used — that before does not, by
// message without its position and counted, so a second unused variable of
// the same name counts. Both are type-checked in this process with every
// import an empty complete package, so nothing is built, downloaded or read;
// the errors that this causes (an undefined name in an import) are hard and
// are not compared. A text go/parser cannot read is left to the reparse.
func leavesUnused(before, after []byte) bool {
	was, ok := softErrors(before)
	if !ok {
		return false
	}
	now, ok := softErrors(after)
	if !ok {
		return false
	}
	for message, count := range now {
		if count > was[message] {
			return true
		}
	}
	return false
}

func softErrors(text []byte) (map[string]int, bool) {
	files := token.NewFileSet()
	file, err := goparser.ParseFile(files, "source.go", text, goparser.SkipObjectResolution)
	if err != nil {
		return nil, false
	}
	counts := map[string]int{}
	config := types.Config{
		Importer: emptyPackages{},
		Error: func(err error) {
			var typed types.Error
			if errors.As(err, &typed) && typed.Soft {
				counts[typed.Msg]++
			}
		},
	}
	_, _ = config.Check(file.Name.Name, files, []*ast.File{file}, nil)
	return counts, true
}

// emptyPackages answers every import path with an empty, complete package,
// named as the path's last element names it (a /vN major version and a
// .vN suffix left out).
type emptyPackages struct{}

var majorVersion = regexp.MustCompile(`^v[0-9]+$`)

func (emptyPackages) Import(path string) (*types.Package, error) {
	segments := strings.Split(path, "/")
	name := segments[len(segments)-1]
	if len(segments) > 1 && majorVersion.MatchString(name) {
		name = segments[len(segments)-2]
	}
	if at := strings.LastIndex(name, ".v"); at > 0 && majorVersion.MatchString(name[at+1:]) {
		name = name[:at]
	}
	name = strings.Map(func(r rune) rune {
		if r == '-' || r == '.' {
			return '_'
		}
		return r
	}, name)
	pkg := types.NewPackage(path, name)
	pkg.MarkComplete()
	return pkg, nil
}
