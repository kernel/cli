package browserview

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeAndMapCursorShape(t *testing.T) {
	assert.Equal(t, "pointer", NormalizeCursorShape("pointer"))
	assert.Equal(t, "grab", NormalizeCursorShape(`url("hand.png") 4 4, grab`))
	assert.Equal(t, "default", NormalizeCursorShape("auto"))
	assert.Equal(t, "default", NormalizeCursorShape("pointer\x1b]0;pwn\x07"))
	assert.Equal(t, "n-resize", MapCursorShapeForTerminal("nw-resize", true))
	assert.Equal(t, "s-resize", MapCursorShapeForTerminal("se-resize", true))
	assert.Equal(t, "ns-resize", MapCursorShapeForTerminal("nesw-resize", true))
	assert.Equal(t, "nesw-resize", MapCursorShapeForTerminal("nesw-resize", false))
	assert.Equal(t, "\x1b]22;pointer\x1b\\", encodeOSC22Cursor("pointer", false))
	assert.Equal(t, "\x1b]22;text\x1b\\", restoreOSC22Cursor())
}

func TestCursorTrackerDeduplicationAndReset(t *testing.T) {
	tr := newCursorTracker(true)
	assert.Empty(t, tr.Reset(), "reset without prior update emits nothing")
	assert.Equal(t, "\x1b]22;n-resize\x1b\\", tr.Update("nw-resize"))
	assert.Empty(t, tr.Update("ne-resize"), "same mapped drawn shape deduplicates")
	assert.Equal(t, "\x1b]22;pointer\x1b\\", tr.Update("pointer"))
	assert.Equal(t, "\x1b]22;text\x1b\\", tr.Reset())
	assert.Empty(t, tr.Reset(), "second reset is a no-op")
	assert.Equal(t, "\x1b]22;pointer\x1b\\", tr.Update("pointer"))
}

func TestDecodeBindingCallAndIsolatedWorld(t *testing.T) {
	params, err := json.Marshal(map[string]any{
		"name":               cursorBindingName,
		"payload":            "grab",
		"executionContextId": 42,
	})
	require.NoError(t, err)
	call, ok := decodeBindingCall(params)
	require.True(t, ok)
	assert.Equal(t, cursorBindingName, call.Name)
	assert.Equal(t, "grab", call.Payload)
	assert.Equal(t, 42, call.ExecutionContextID)
	assert.Contains(t, cursorWatcherScript, "__kernelCursorDispose")
}
