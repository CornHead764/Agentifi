package connector

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/billers"
	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/provider"
)

func TestAPortalOnTheServersOwnNetworkIsNotOpened(t *testing.T) {
	module, err := billers.New().Pick(string(domain.BillerMyChart))
	require.NoError(t, err)
	engine := Bills{&Engine{}}
	for answer, refused := range map[string]bool{
		"10.0.0.8": true, "127.0.0.1": true, "fd00::1": true, "8.8.8.8": false, "": true,
	} {
		engine.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
			require.Equal(t, "portal.example.org", host)
			if answer == "" {
				return nil, errors.New("no such host")
			}
			return []netip.Addr{netip.MustParseAddr("8.8.4.4"), netip.MustParseAddr(answer)}, nil
		}
		_, err = engine.aimed(module, "https://portal.example.org/Portal")
		if refused {
			require.ErrorIs(t, err, provider.ErrAgentBadRequest, answer)
			if answer != "" {
				require.NotContains(t, err.Error(), answer)
			}
		} else {
			require.NoError(t, err, answer)
		}
	}
}
