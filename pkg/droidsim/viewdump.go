package droidsim

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ViewDump is the parsed `dump-views` reply: the display and every window of
// the app process, bottom to top.
type ViewDump struct {
	Display Display  `json:"display"`
	Windows []Window `json:"windows"`
}

// Window is one window of the app (activity, dialog, popup).
type Window struct {
	Name           string `json:"name"`
	Title          string `json:"title"`
	Type           int    `json:"type"`
	Frame          []int  `json:"frame"`
	DrawsFinished  int    `json:"drawsFinished"`
	Focused        bool   `json:"focused"`
	HasWindowFocus bool   `json:"hasWindowFocus"`
	Root           *Node  `json:"root"`
}

// Node is one view, or one Compose semantics node (Virtual).
//
// Optional booleans are pointers: droidsim leaves out what a node does not
// report (checked, selected, scrollable, ... are not reported at the time of
// writing), and absent must not read as false where it matters.
type Node struct {
	Class      string  `json:"class"`
	ID         *string `json:"id"`
	ResourceID *string `json:"resourceId"`
	TestTag    *string `json:"testTag"`
	Bounds     []int   `json:"bounds"`
	Visibility string  `json:"visibility"`
	Shown      *bool   `json:"shown"`
	Virtual    bool    `json:"virtual"`
	VirtualID  int64   `json:"virtualId"`

	Text *string `json:"text"`
	Desc *string `json:"desc"`
	Hint *string `json:"hint"`
	// Error is the field's validation error, when reported.
	Error *string `json:"error"`

	Focused       bool  `json:"focused"`
	HasFocus      bool  `json:"hasFocus"`
	Focusable     bool  `json:"focusable"`
	Enabled       *bool `json:"enabled"`
	Clickable     bool  `json:"clickable"`
	LongClickable bool  `json:"longClickable"`
	Checkable     *bool `json:"checkable"`
	Checked       *bool `json:"checked"`
	Selected      *bool `json:"selected"`
	Scrollable    *bool `json:"scrollable"`
	Password      *bool `json:"password"`

	Children []*Node `json:"children"`
}

// ParseViewDump decodes a `dump-views` payload.
func ParseViewDump(data []byte) (*ViewDump, error) {
	var d ViewDump
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("droidsim: dump-views: %w", err)
	}
	return &d, nil
}

// IsShown reports whether the node is drawn: shown (when reported) and
// VISIBLE (when reported).
func (n *Node) IsShown() bool {
	if n.Shown != nil && !*n.Shown {
		return false
	}
	return n.Visibility == "" || n.Visibility == "VISIBLE"
}

// IsEnabled reports enabled, true when not reported.
func (n *Node) IsEnabled() bool { return n.Enabled == nil || *n.Enabled }

// Rect returns left, top, right, bottom (zeros when missing).
func (n *Node) Rect() (l, t, r, b int) {
	if len(n.Bounds) != 4 {
		return 0, 0, 0, 0
	}
	return n.Bounds[0], n.Bounds[1], n.Bounds[2], n.Bounds[3]
}

// Str returns *p or "".
func Str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// FocusedNode returns the deepest focused node, searching windows top first.
func (d *ViewDump) FocusedNode() *Node {
	if d == nil {
		return nil
	}
	for i := len(d.Windows) - 1; i >= 0; i-- {
		if n := deepestFocused(d.Windows[i].Root); n != nil {
			return n
		}
	}
	return nil
}

// InputFocus returns the deepest focused node of the window that has input
// focus, the one the IME types into, or nil while no window has it.
func (d *ViewDump) InputFocus() *Node {
	if d == nil {
		return nil
	}
	for i := len(d.Windows) - 1; i >= 0; i-- {
		if d.Windows[i].HasWindowFocus {
			return deepestFocused(d.Windows[i].Root)
		}
	}
	return nil
}

// IsEditor reports whether the node is a text field: an EditText or a
// subclass of it. droidsim reports Compose text fields as EditText too.
func (n *Node) IsEditor() bool {
	return n != nil && strings.HasSuffix(n.Class, "EditText")
}

func deepestFocused(n *Node) *Node {
	if n == nil || !n.IsShown() {
		return nil
	}
	for _, c := range n.Children {
		if f := deepestFocused(c); f != nil {
			return f
		}
	}
	if n.Focused {
		return n
	}
	return nil
}

// WindowsDrawn reports whether the dump has at least one window that has
// finished a draw.
func (d *ViewDump) WindowsDrawn() bool {
	if d == nil {
		return false
	}
	for _, w := range d.Windows {
		if w.DrawsFinished > 0 && w.Root != nil {
			return true
		}
	}
	return false
}
