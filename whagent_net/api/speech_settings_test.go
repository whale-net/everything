package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/api/handlers"
)

func TestParseSpeechRestrictProviders(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    bool
		wantErr bool
	}{
		{name: "unset defaults to false", raw: "", want: false},
		{name: "true", raw: "true", want: true},
		{name: "false", raw: "false", want: false},
		{name: "uppercase true", raw: "TRUE", want: true},
		{name: "numeric one", raw: "1", want: true},
		{name: "numeric zero", raw: "0", want: false},
		{name: "unparseable fails startup", raw: "sometimes", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseSpeechRestrictProviders(tc.raw)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "WHAGENT_SPEECH_RESTRICT_PROVIDERS")
				assert.False(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseSpeechMaxChars(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    int
		wantErr string
	}{
		{name: "unset defaults", raw: "", want: handlers.DefaultSpeechMaxChars},
		{name: "lower bound", raw: "100", want: 100},
		{name: "override", raw: "500", want: 500},
		{name: "override with whitespace", raw: " 750 ", want: 750},
		{name: "upper bound", raw: "10000", want: 10000},
		{name: "below lower bound", raw: "99", wantErr: "WHAGENT_SPEECH_MAX_CHARS=99 must be between 100 and 10000"},
		{name: "above upper bound", raw: "10001", wantErr: "WHAGENT_SPEECH_MAX_CHARS=10001 must be between 100 and 10000"},
		{name: "zero", raw: "0", wantErr: "WHAGENT_SPEECH_MAX_CHARS=0 must be between 100 and 10000"},
		{name: "negative", raw: "-5", wantErr: "WHAGENT_SPEECH_MAX_CHARS=-5 must be between 100 and 10000"},
		{name: "non-numeric", raw: "lots", wantErr: "parse WHAGENT_SPEECH_MAX_CHARS"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseSpeechMaxChars(tc.raw)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				assert.Zero(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSpeechSettingsDefaultsAndOverrides(t *testing.T) {
	assert.Equal(t, "hexgrad/kokoro-82m", handlers.DefaultSpeechModel)
	assert.Equal(t, "af_heart", handlers.DefaultSpeechVoice)
	assert.Equal(t, 1000, handlers.DefaultSpeechMaxChars)
	assert.Equal(t, 100, handlers.MinSpeechMaxChars)
	assert.Equal(t, 10000, handlers.MaxSpeechMaxChars)

	t.Run("model unset uses default", func(t *testing.T) {
		t.Setenv("WHAGENT_SPEECH_MODEL", "")
		assert.Equal(t, handlers.DefaultSpeechModel, getEnv("WHAGENT_SPEECH_MODEL", handlers.DefaultSpeechModel))
	})

	t.Run("model override", func(t *testing.T) {
		t.Setenv("WHAGENT_SPEECH_MODEL", "test/tts-override")
		assert.Equal(t, "test/tts-override", getEnv("WHAGENT_SPEECH_MODEL", handlers.DefaultSpeechModel))
	})
}
