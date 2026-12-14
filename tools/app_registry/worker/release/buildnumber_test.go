package release

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFirmwareBuildNumber_Prod(t *testing.T) {
	now := func() time.Time { return time.Unix(1, 0) }
	ok := map[string]uint32{
		"v1.2.3":        1002003,
		"v0.0.1":        1,
		"v1.999.999":    1999999,
		"v4294.967.295": 4294967295,
	}
	for v, want := range ok {
		got, err := FirmwareBuildNumber("sb", v, false, now)
		require.NoError(t, err, v)
		require.Equal(t, want, got, v)
		again, _ := FirmwareBuildNumber("sb", v, false, now)
		require.Equal(t, got, again)
	}
	bad := map[string]string{
		"v1.2.3-rc1":                "plain vMAJOR.MINOR.PATCH only",
		"v1.2.3+b5":                 "plain vMAJOR.MINOR.PATCH only",
		"1.2.3":                     "plain vMAJOR.MINOR.PATCH only",
		"v1.1000.0":                 "MINOR and PATCH must be below 1000",
		"v1.0.1000":                 "MINOR and PATCH must be below 1000",
		"v4295.0.0":                 "must fit u32",
		"v4294.967.296":             "must fit u32",
		"v99999999999999999999.0.0": "must fit u32",
	}
	for v, rule := range bad {
		_, err := FirmwareBuildNumber("sb", v, false, now)
		require.Error(t, err, v)
		require.Contains(t, err.Error(), rule, v)
		require.Contains(t, err.Error(), `"sb"`)
		require.Contains(t, err.Error(), v)
	}
}

func TestFirmwareBuildNumber_Dev(t *testing.T) {
	now := func() time.Time { return time.Unix(1_800_000_000, 0) }
	for _, v := range []string{"v1.2.3-dev.4", "weird", "v1.2.3"} {
		got, err := FirmwareBuildNumber("sb", v, true, now)
		require.NoError(t, err)
		require.Equal(t, uint32(1_800_000_000), got)
	}
	_, err := FirmwareBuildNumber("sb", "x", true, func() time.Time { return time.Unix(0, 0) })
	require.Error(t, err)
	_, err = FirmwareBuildNumber("sb", "x", true, func() time.Time { return time.Unix(1<<33, 0) })
	require.Error(t, err)
}
