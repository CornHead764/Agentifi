package billmail

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStrippingManyBlocksTakesTimeInProportion(t *testing.T) {
	body := "before" + strings.Repeat("<script>x</script>y", 200_000) + "after"
	started := time.Now()
	text := StripHTML(body)
	require.Less(t, time.Since(started), 10*time.Second)
	require.True(t, strings.HasPrefix(text, "beforeyyy"))
	require.True(t, strings.HasSuffix(text, "yyafter"))
	require.NotContains(t, text, "x")
}
