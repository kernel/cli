package browserview

import "strings"

// TmuxWrapper wraps escape sequences in tmux DCS passthrough so they reach the
// terminal tmux is attached to instead of being interpreted (and dropped) by tmux.
type TmuxWrapper struct {
	Enabled bool
}

// NewTmuxWrapper enables passthrough when the process runs inside tmux. TERM is
// checked as well because TMUX does not survive an ssh hop out of a tmux pane.
func NewTmuxWrapper(getenv func(string) string) TmuxWrapper {
	if getenv == nil {
		return TmuxWrapper{}
	}
	if getenv("TMUX") != "" {
		return TmuxWrapper{Enabled: true}
	}
	term := strings.ToLower(strings.TrimSpace(getenv("TERM")))
	return TmuxWrapper{Enabled: strings.HasPrefix(term, "tmux")}
}

// Wrap returns seq as ESC P tmux; <seq with every ESC doubled> ESC \.
// When the wrapper is disabled seq is returned unchanged.
func (t TmuxWrapper) Wrap(seq []byte) []byte {
	if !t.Enabled {
		return seq
	}
	return t.appendWrapped(make([]byte, 0, len(seq)+16), seq)
}

// WrapString is Wrap for string sequences.
func (t TmuxWrapper) WrapString(s string) string {
	if !t.Enabled {
		return s
	}
	return string(t.Wrap([]byte(s)))
}

func (t TmuxWrapper) appendWrapped(dst, seq []byte) []byte {
	if !t.Enabled {
		return append(dst, seq...)
	}
	dst = append(dst, "\x1bPtmux;"...)
	for _, b := range seq {
		if b == 0x1b {
			dst = append(dst, 0x1b)
		}
		dst = append(dst, b)
	}
	return append(dst, "\x1b\\"...)
}
