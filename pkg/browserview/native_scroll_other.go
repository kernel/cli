//go:build !darwin

package browserview

import "context"

// NativeScrollClient is a no-op outside macOS; StartNativeScroll always
// returns a nil client, and every method is safe to call on it.
type NativeScrollClient struct{}

func StartNativeScroll(context.Context, bool, func(string) string) (*NativeScrollClient, error) {
	return nil, nil
}

func (*NativeScrollClient) Events() <-chan NativeInputEvent { return nil }

func (*NativeScrollClient) SetFocused(bool) {}

func (*NativeScrollClient) Close() error { return nil }
