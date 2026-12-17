package hoglake

import (
	"testing"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidate(t *testing.T) {
	cases := []struct {
		name    string
		raw     pluginsdk.RawConfig
		wantErr string // substring; "" means valid
	}{
		{"no auth", pluginsdk.RawConfig{"host": "http://h:8080"}, ""},
		{"token", pluginsdk.RawConfig{"host": "http://h:8080", "token": "t"}, ""},
		{"client credentials", pluginsdk.RawConfig{"host": "http://h:8080", "token_uri": "http://idp/token", "client_id": "c", "client_secret": "s"}, ""},
		{"client credentials with audience", pluginsdk.RawConfig{"host": "http://h:8080", "token_uri": "http://idp/token", "client_id": "c", "client_secret": "s", "audience": "hoglake"}, ""},
		{"missing host", pluginsdk.RawConfig{}, "host"},
		{"bad host", pluginsdk.RawConfig{"host": "not a url"}, "host"},
		{"token and client credentials", pluginsdk.RawConfig{"host": "http://h:8080", "token": "t", "client_id": "c"}, "token"},
		{"partial client credentials", pluginsdk.RawConfig{"host": "http://h:8080", "token_uri": "http://idp/token", "client_id": "c"}, "client_secret"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (&Source{}).Validate(tc.raw)
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestValidateTrimsTrailingSlashAndAppliesDefaults(t *testing.T) {
	s := &Source{}
	_, err := s.Validate(pluginsdk.RawConfig{"host": "http://h:8080/"})
	require.NoError(t, err)
	assert.Equal(t, "http://h:8080", s.config.Host)
	assert.True(t, s.config.VerifySSL)
	assert.True(t, s.config.IncludeViews)
}

func TestValidateErrorNeverEchoesSecrets(t *testing.T) {
	_, err := (&Source{}).Validate(pluginsdk.RawConfig{"host": "http://h:8080", "token": "sekrit-token", "client_secret": "sekrit-secret"})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "sekrit")
}

func TestMeta(t *testing.T) {
	m := Meta()
	assert.Equal(t, "hoglake", m.ID)
	assert.Equal(t, "data-lake", m.Category)
	assert.Len(t, m.AssetSchemas, 4)
}

func TestMetaDeclaresAMarmotVersionFloor(t *testing.T) {
	assert.Equal(t, ">=0.13.0", Meta().MarmotVersion)
}

func TestValidateExplicitFalseOverridesTrueDefaults(t *testing.T) {
	s := &Source{}
	_, err := s.Validate(pluginsdk.RawConfig{"host": "http://h:8080", "verify_ssl": false, "include_views": false})
	require.NoError(t, err)
	assert.False(t, s.config.VerifySSL)
	assert.False(t, s.config.IncludeViews)
}
