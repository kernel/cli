package cmd

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChallengeHandlingFlagsRegistered(t *testing.T) {
	for _, cmd := range []*cobra.Command{
		browsersCreateCmd, browsersUpdateCmd,
		browserPoolsCreateCmd, browserPoolsUpdateCmd,
		authConnectionsCreateCmd, authConnectionsUpdateCmd, authConnectionsLoginCmd,
	} {
		t.Run(cmd.CommandPath(), func(t *testing.T) {
			flag := cmd.Flags().Lookup("challenge-handling")
			require.NotNil(t, flag)
			assert.Equal(t, "true", flag.NoOptDefVal)
			legacy := cmd.Flags().Lookup("captcha-solver")
			require.NotNil(t, legacy)
			assert.Contains(t, legacy.Usage, "Deprecated alias for --challenge-handling")
			mode := cmd.Flags().Lookup("proxy-mode")
			require.NotNil(t, mode)
			assert.Contains(t, mode.Usage, "auto")
		})
	}
}

func TestValidateChallengeHandlingFlags(t *testing.T) {
	unset := BoolFlag{}
	off := BoolFlag{Set: true, Value: false}
	on := BoolFlag{Set: true, Value: true}
	for _, tc := range []struct {
		name                       string
		stealth, challenge, legacy BoolFlag
		wantErr                    string
	}{
		{"omitted", unset, unset, unset, ""},
		{"matching aliases", unset, off, off, ""},
		{"conflicting aliases", unset, off, on, "cannot have different values"},
		{"canonical conflicts with stealth", on, off, unset, "--stealth=true cannot be combined with --challenge-handling=false"},
		{"legacy conflicts with stealth", on, unset, off, "--stealth=true cannot be combined with --captcha-solver=false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateChallengeHandlingFlags(tc.stealth, tc.challenge, tc.legacy)
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
		})
	}
}
