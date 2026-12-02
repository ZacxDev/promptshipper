// The picker's FORM mode: when a row with declared inputs is selected,
// the list is replaced by one or more lines per field so the operator can fill
// values before the paste is spawned. A `text` field WRAPS its value across as
// many lines as it needs (a long value — typed, or restored from the remembered
// store — has to stay readable); `select`/`multiselect` stay on one line.
//
// 🔴 STRUCTURALLY A MODE, like shared: esc returns to the LIST, not out of
// the picker; the key table is disjoint; nothing falls through to browse.
package picker

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/ZacxDev/promptshipper/desktop/snip/internal/artifact"
	"github.com/ZacxDev/promptshipper/desktop/snip/internal/form"
	"github.com/ZacxDev/promptshipper/desktop/snip/internal/ui"
	"github.com/ZacxDev/promptshipper/desktop/snip/internal/values"
)

// prefillFormValues returns the initial values map for a snippet's inputs:
// the row's DECLARED default for each input, overridden by a remembered value
// when one exists. A remembered `select` value that is no longer among the
// input's options is dropped, so the declared default stands.
//
// 🔴 THE REMEMBERED VALUE WINS FOR EVERY TYPE. The declared default is only a
// fallback; it must not overwrite a remembered value.
func (m *Model) prefillFormValues(s artifact.Snippet) map[string]string {
	vals := make(map[string]string, len(s.Inputs))
	var vf *values.File
	if path, err := values.Path(); err == nil {
		vf = values.Load(path)
	}
	for _, in := range s.Inputs {
		v := form.EffectiveDefault(in)
		if vf != nil {
			if rv, _, ok := vf.Get(s.Label, in.Name); ok {
				if in.Type == "select" {
					if inOptionVal(rv, in.Options) {
						v = rv
					} else {
						vf.Remove(s.Label, in.Name)
					}
				} else {
					v = rv
				}
			}
		}
		vals[in.Name] = v
	}
	return vals
}

func inOptionVal(v string, opts []string) bool {
	for _, o := range opts {
		if o == v {
			return true
		}
	}
	return false
}

// stepForm is the form mode's whole key table. 🔴 DISJOINT: every key it does
// not name is swallowed.
func (m Model) stepForm(msg tea.KeyPressMsg) (Model, []Intent) {
	switch msg.String() {
	case "esc":
		m.mode = modeBrowse
		m.query = ""
		m.cursor = 0
		m.notice = ""
		m.refilter()
		return m, nil
	case "ctrl+c":
		m.Canceled, m.quit = true, true
		return m, nil
	case "enter", "return":
		if m.formSnippet.HasInputs() {
			for _, in := range m.formSnippet.Inputs {
				if in.IsRequired() {
					v := m.formValues[in.Name]
					if strings.TrimSpace(v) == "" {
						m.notice = fmt.Sprintf("%s is required", form.PromptFor(in))
						return m, nil
					}
				}
			}
		}
		m.Selected = m.formSnippet.Label
		m.rememberFormValues()
		return m, []Intent{FormSubmit{Label: m.formSnippet.Label, Values: m.formValues}}
	case "tab", "down":
		if m.formCursor < len(m.formSnippet.Inputs)-1 {
			m.formCursor++
		}
		m.formOptionCursor = 0
		return m, nil
	case "shift+tab", "up":
		if m.formCursor > 0 {
			m.formCursor--
		}
		m.formOptionCursor = 0
		return m, nil
	case "left":
		if m.formCursor < len(m.formSnippet.Inputs) {
			in := m.formSnippet.Inputs[m.formCursor]
			if in.Type == "select" || in.Type == "multiselect" {
				if m.formOptionCursor > 0 {
					m.formOptionCursor--
				}
				// 🔴 ON A SELECT, MOVING IS CHOOSING. A select has no multi
				// semantics, so the highlighted option IS the value — left/right
				// commits it (brief: "left/right picks and the choice is shown
				// inline"). A multiselect only moves the highlight; space toggles.
				if in.Type == "select" && m.formOptionCursor < len(in.Options) {
					m.formValues[in.Name] = in.Options[m.formOptionCursor]
				}
			}
		}
		return m, nil
	case "right":
		if m.formCursor < len(m.formSnippet.Inputs) {
			in := m.formSnippet.Inputs[m.formCursor]
			if in.Type == "select" || in.Type == "multiselect" {
				if m.formOptionCursor < len(in.Options)-1 {
					m.formOptionCursor++
				}
				if in.Type == "select" && m.formOptionCursor < len(in.Options) {
					m.formValues[in.Name] = in.Options[m.formOptionCursor]
				}
			}
		}
		return m, nil
	case "space":
		// 🔴 THE KEY IS "space", NOT " ". bubbletea reports a real space as
		// Code=KeySpace/Text=" ", whose String() is "space" (Text==" " is the one
		// value String() does not return); a case on " " never matched, so the
		// toggle was dead. Space toggles a multiselect and commits a select; a
		// space in a text field falls through to the typed-text arm below.
		if m.formCursor < len(m.formSnippet.Inputs) {
			in := m.formSnippet.Inputs[m.formCursor]
			if in.Type == "select" {
				if m.formOptionCursor < len(in.Options) {
					m.formValues[in.Name] = in.Options[m.formOptionCursor]
				}
				return m, nil
			}
			if in.Type == "multiselect" {
				if m.formOptionCursor < len(in.Options) {
					m.formValues[in.Name] = toggleMultiOpt(m.formValues[in.Name], in.Options[m.formOptionCursor], form.JoinFor(in))
				}
				return m, nil
			}
		}
	case "backspace":
		if m.formCursor < len(m.formSnippet.Inputs) {
			in := m.formSnippet.Inputs[m.formCursor]
			if in.Type == "text" {
				m.formValues[in.Name] = deleteRuneBackward(m.formValues[in.Name])
			}
		}
		return m, nil
	case WordDeleteKey, WordDeleteAltKey:
		// Delete the previous WORD in the text field — the chord the terminal
		// sends for Ctrl+Backspace (see edit.go). Inert on a select or a
		// multiselect, whose value is chosen rather than typed: there is no
		// word to delete and `ctrl+u` is not bound for them either.
		if m.formCursor < len(m.formSnippet.Inputs) {
			in := m.formSnippet.Inputs[m.formCursor]
			if in.Type == "text" {
				m.formValues[in.Name] = deleteWordBackward(m.formValues[in.Name])
			}
		}
		return m, nil
	case "ctrl+u":
		if m.formCursor < len(m.formSnippet.Inputs) {
			in := m.formSnippet.Inputs[m.formCursor]
			if in.Type == "text" {
				m.formValues[in.Name] = ""
			}
		}
		return m, nil
	}
	if msg.Text != "" && msg.Mod == 0 {
		if m.formCursor < len(m.formSnippet.Inputs) {
			in := m.formSnippet.Inputs[m.formCursor]
			if in.Type == "text" {
				m.formValues[in.Name] += msg.Text
			}
		}
	}
	return m, nil
}

func toggleMultiOpt(current, opt, join string) string {
	if current == "" {
		return opt
	}
	parts := strings.Split(current, join)
	for i, p := range parts {
		if strings.TrimSpace(p) == strings.TrimSpace(opt) {
			newParts := append(parts[:i], parts[i+1:]...)
			return strings.Join(newParts, join)
		}
	}
	return current + join + opt
}

func (m *Model) rememberFormValues() {
	path, err := values.Path()
	if err != nil {
		return
	}
	vf := values.Load(path)
	now := time.Now().UnixMilli()
	for _, in := range m.formSnippet.Inputs {
		vf.Set(m.formSnippet.Label, in.Name, m.formValues[in.Name], now)
	}
	_ = values.Save(path, vf)
}

// --- form rendering -----------------------------------------------------------

// formRowLines renders ONE declared input as one or more display lines. The
// plural is the whole point: a TEXT field WRAPS, it does not truncate.
//
// 🔴 A TEXT VALUE IS ARBITRARY LENGTH AND THE OPERATOR HAS TO READ IT BACK. A
// single truncated line made that impossible in exactly the two cases that
// matter — typing a long value, and reopening the form on a remembered long
// value (values.go) — which is the defect this shape fixes. select/multiselect
// stay one line: their value is a chosen option name followed by the option
// list, both short by construction, and neither is typed.
//
// 🔴 EVERY RETURNED LINE IS ALREADY ≤ m.Width CELLS WIDE, so Lines() appends
// them straight onto the frame without re-measuring. Continuation lines are
// indented to the value's START COLUMN (a hanging indent), so a wrapped value
// still reads as one field rather than as new rows.
func (m Model) formRowLines(i int) []string {
	if i >= len(m.formSnippet.Inputs) {
		return nil
	}
	in := m.formSnippet.Inputs[i]
	selected := i == m.formCursor

	prefix := "  "
	if selected {
		prefix = ui.StyPointer.Render("▍") + " "
	}
	promptStyle := ui.StyDim
	if selected {
		promptStyle = ui.StyCursor
	}

	switch in.Type {
	case "text":
		// 🔴 THE REQUIRED MARKER RIDES THE PROMPT, NOT THE VALUE. On the value
		// it would sit at the end of a line that now CONTINUES, so it would
		// either be pushed onto its own line or truncated away; on the prompt
		// ("Service*:") it is always visible and never interferes with the
		// wrap. It is shown for text only — select/multiselect cannot be left
		// empty, so a required marker on them would say nothing.
		label := form.PromptFor(in)
		if in.IsRequired() {
			label += "*"
		}
		head := prefix + promptStyle.Render(label+": ")

		val := m.formValues[in.Name]
		if selected {
			val += "█" // the caret is always at the end of the value
		}
		startCol := lipgloss.Width(head)
		avail := m.Width - startCol
		if avail < 1 {
			// A prompt wider than the terminal: give the value one cell rather
			// than zero, so wrapping degrades to one glyph per line instead of
			// an infinite loop or a dropped value.
			avail = 1
		}
		chunks := wrapDisplay(val, avail)
		out := make([]string, 0, len(chunks))
		indent := strings.Repeat(" ", startCol)
		for j, chunk := range chunks {
			line := indent + chunk
			if j == 0 {
				line = head + chunk
			}
			// 🔴 THE LAST LINE OF DEFENCE FOR THE WIDTH INVARIANT. wrapDisplay
			// sizes its chunks to `avail` = m.Width − startCol, but a prompt
			// WIDER than the terminal (startCol ≥ m.Width) or a single glyph
			// wider than a one-cell line (a wide rune at avail == 1) can still
			// compose a line past m.Width — and a glyph can never be split. A
			// normal line is already ≤ m.Width, so truncate is a no-op for it
			// and this only clips the degenerate cases.
			out = append(out, truncate(line, m.Width))
		}
		return out

	case "select", "multiselect":
		// One line: the value is a chosen option (or joined options) followed
		// by the option list, all short by construction.
		cur := m.formValues[in.Name]
		opts := renderOptionList(in.Options, m.formOptionCursor, selected)
		line := prefix + promptStyle.Render(form.PromptFor(in)+": ") + cur + "  " + opts
		return []string{truncate(line, m.Width)}
	}
	return nil
}

// wrapDisplay wraps s onto lines of at most width DISPLAY cells. It breaks at
// spaces where it can, and hard-breaks a single word that does not fit, so a
// long unbroken value (a URL, a base64 blob) is still fully readable rather than
// overflowing the terminal. Embedded newlines are hard breaks. It always
// returns at least one line, so an empty value still renders its field.
//
// 🔴 IT MEASURES WITH lipgloss.Width, NOT len(): a wide glyph occupies two
// cells and a combining rune none, and the frame-width invariant the caller
// depends on is a cell count.
func wrapDisplay(s string, width int) []string {
	if width < 1 {
		width = 1
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		// Preserve the paragraph's LEADING spaces. Splitting on " " turns them
		// into empty words that the `lineW == 0` arm drops, so "  x" would
		// render as "x"; interior runs already survive. Re-attach them to this
		// paragraph's first output line.
		lead := para[:len(para)-len(strings.TrimLeft(para, " "))]
		para = para[len(lead):]
		start := len(out)
		line := ""
		lineW := 0
		for _, word := range strings.Split(para, " ") {
			ww := lipgloss.Width(word)
			if ww > width {
				// The word alone is wider than a line: flush what is on the
				// line, then hard-break the word. Its LAST piece stays on
				// `line` so a following word can fill the remainder, rather
				// than every piece being forced onto its own line.
				if lineW > 0 {
					out = append(out, line)
					line, lineW = "", 0
				}
				pieces := hardSplitDisplay(word, width)
				for k, p := range pieces {
					if k == len(pieces)-1 {
						line, lineW = p, lipgloss.Width(p)
					} else {
						out = append(out, p)
					}
				}
				continue
			}
			switch {
			case lineW == 0:
				line, lineW = word, ww
			case lineW+1+ww <= width:
				line += " " + word
				lineW += 1 + ww
			default:
				out = append(out, line)
				line, lineW = word, ww
			}
		}
		out = append(out, line)
		if lead != "" {
			out[start] = lead + out[start]
		}
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

// hardSplitDisplay breaks s into chunks each at most width display cells —
// rune-wise, so a multi-byte glyph is never split down the middle.
func hardSplitDisplay(s string, width int) []string {
	if width < 1 {
		width = 1
	}
	var out []string
	var b strings.Builder
	used := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if used > 0 && used+rw > width {
			out = append(out, b.String())
			b.Reset()
			used = 0
		}
		b.WriteRune(r)
		used += rw
	}
	out = append(out, b.String())
	return out
}

func renderOptionList(opts []string, cursor int, focused bool) string {
	if len(opts) == 0 {
		return ""
	}
	var b strings.Builder
	for i, o := range opts {
		if i > 0 {
			b.WriteString(" ")
		}
		if focused && i == cursor {
			b.WriteString(ui.StyCursor.Render(o))
		} else {
			b.WriteString(ui.StyDim.Render(o))
		}
	}
	return b.String()
}

func (m Model) formFooter() string {
	d := ui.StyDim
	sep := d.Render("  ·  ")
	parts := []string{
		ui.StyKey.Render("tab/↑/↓") + d.Render(" field"),
		ui.StyKey.Render("←/→") + d.Render(" option"),
		ui.StyKey.Render("space") + d.Render(" toggle"),
		ui.StyKey.Render("⏎") + d.Render(" submit"),
		ui.StyKey.Render("ctrl+u") + d.Render(" clear"),
		ui.StyKey.Render("esc") + d.Render(" back"),
		d.Render(fmt.Sprintf("%d fields", len(m.formSnippet.Inputs))),
	}
	return joinToWidth(parts, sep, m.Width)
}
