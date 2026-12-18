package browserview

import (
	"bytes"
	"testing"
)

func envFrom(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestTmuxWrapperWrapDoublesEscapes(t *testing.T) {
	seq := []byte("\x1b_Gi=1;AA\x1b\\")

	off := TmuxWrapper{}
	if got := off.Wrap(seq); !bytes.Equal(got, seq) {
		t.Fatalf("disabled wrapper changed the sequence: %q", got)
	}
	if got := off.WrapString(string(seq)); got != string(seq) {
		t.Fatalf("disabled WrapString changed the sequence: %q", got)
	}

	on := TmuxWrapper{Enabled: true}
	want := "\x1bPtmux;\x1b\x1b_Gi=1;AA\x1b\x1b\\\x1b\\"
	if got := on.Wrap(seq); string(got) != want {
		t.Fatalf("Wrap = %q, want %q", got, want)
	}
	if got := on.WrapString(string(seq)); got != want {
		t.Fatalf("WrapString = %q, want %q", got, want)
	}
	if string(seq) != "\x1b_Gi=1;AA\x1b\\" {
		t.Fatalf("Wrap mutated its input: %q", seq)
	}
}

func TestTmuxWrapperWrapEdgeCases(t *testing.T) {
	on := TmuxWrapper{Enabled: true}
	if got := on.Wrap(nil); string(got) != "\x1bPtmux;\x1b\\" {
		t.Fatalf("empty wrap = %q", got)
	}
	if got := on.WrapString("\x1b\x1b"); got != "\x1bPtmux;\x1b\x1b\x1b\x1b\x1b\\" {
		t.Fatalf("consecutive escapes = %q", got)
	}
	if got := on.WrapString("plain"); got != "\x1bPtmux;plain\x1b\\" {
		t.Fatalf("plain text = %q", got)
	}
}

func TestNewTmuxWrapper(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"no tmux", map[string]string{"TERM": "xterm-ghostty"}, false},
		{"TMUX set", map[string]string{"TMUX": "/tmp/tmux-501/default,123,0", "TERM": "screen-256color"}, true},
		{"TERM tmux over ssh", map[string]string{"TERM": "tmux-256color", "SSH_CONNECTION": "1 2 3 4"}, true},
		{"TERM screen is not tmux", map[string]string{"TERM": "screen-256color"}, false},
		{"empty", map[string]string{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NewTmuxWrapper(envFrom(tc.env)).Enabled; got != tc.want {
				t.Fatalf("Enabled = %v, want %v", got, tc.want)
			}
		})
	}
	if NewTmuxWrapper(nil).Enabled {
		t.Fatal("nil getenv must disable the wrapper")
	}
}
