package config

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func webSearchAgentYAML(extra string) []byte {
	return []byte("agents:\n  - agent_id: searcher\n    model: test-model\n    tools: none\n" + extra)
}

func TestParse_WebSearch_DecodesAndNeedsNoToolSet(t *testing.T) {
	_, agents, err := Parse(webSearchAgentYAML("    web_search: true\n    web_search_max_searches: 3\n"))
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.True(t, agents[0].WebSearch)
	require.NotNil(t, agents[0].WebSearchMaxSearches)
	assert.Equal(t, 3, *agents[0].WebSearchMaxSearches)
}

func TestParse_WebSearch_OffAndUnboundedWhenUnset(t *testing.T) {
	_, agents, err := Parse(webSearchAgentYAML(""))
	require.NoError(t, err)
	assert.False(t, agents[0].WebSearch)
	assert.Nil(t, agents[0].WebSearchMaxSearches)
}

func TestParse_WebSearchMaxSearches_Range(t *testing.T) {
	for n, ok := range map[int]bool{-1: false, 0: false, 1: true, 5: true, 6: false} {
		_, _, err := Parse(webSearchAgentYAML(fmt.Sprintf("    web_search_max_searches: %d\n", n)))
		if ok {
			assert.NoError(t, err, "max_searches %d", n)
		} else {
			assert.ErrorContains(t, err, "web_search_max_searches must be between 1 and 5", "max_searches %d", n)
		}
	}
}

func TestParse_WebSearch_NonBoolRejected(t *testing.T) {
	for _, v := range []string{"maybe", "1", "\"true\""} {
		_, _, err := Parse(webSearchAgentYAML("    web_search: " + v + "\n"))
		assert.Error(t, err, "web_search: %s", v)
	}
}
