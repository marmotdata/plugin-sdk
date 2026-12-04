package pluginsdk

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testRoleARN = "arn:aws:iam::123456789012:role/marmot-s3"

func TestAWSFederateDerivesTheAudience(t *testing.T) {
	c := AWSCredentials{RoleARN: testRoleARN, Region: "eu-west-1"}
	raw := RawConfig{}
	require.NoError(t, c.Federate(raw))
	assert.Equal(t, "sts.amazonaws.com", Audience(raw))

	raw = RawConfig{"audience": "marmot"}
	require.NoError(t, c.Federate(raw))
	assert.Equal(t, "sts.amazonaws.com", Audience(raw), "the host mints for STS's audience whatever the config asked")
}

func TestAWSFederateWithoutRoleLeavesTheConfigAlone(t *testing.T) {
	c := AWSCredentials{UseDefault: true, Region: "eu-west-1"}
	raw := RawConfig{}
	require.NoError(t, c.Federate(raw))
	assert.False(t, Federated(raw))

	a := AWSConfig{Credentials: AWSCredentials{Profile: "prod"}}
	require.NoError(t, a.Federate(raw))
	assert.False(t, Federated(raw))
}

func TestAWSFederateRefusals(t *testing.T) {
	cases := []struct {
		name  string
		creds AWSCredentials
		raw   RawConfig
		field string
	}{
		{"audience alone", AWSCredentials{}, RawConfig{"audience": "sts.amazonaws.com"}, "audience"},
		{"not a role arn", AWSCredentials{RoleARN: "arn:aws:iam::123456789012:user/bob", Region: "eu-west-1"}, RawConfig{}, "role_arn"},
		{"role and static keys", AWSCredentials{RoleARN: testRoleARN, ID: "AKIA", Secret: "s", Region: "eu-west-1"}, RawConfig{}, "role_arn"},
		{"role and profile", AWSCredentials{RoleARN: testRoleARN, Profile: "prod", Region: "eu-west-1"}, RawConfig{}, "role_arn"},
		{"role without region", AWSCredentials{RoleARN: testRoleARN}, RawConfig{}, "region"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.creds.Federate(tc.raw)
			var verrs ValidationErrors
			require.ErrorAs(t, err, &verrs)
			require.Len(t, verrs.Errors, 1)
			assert.Equal(t, tc.field, verrs.Errors[0].Field)
		})
	}
}

func TestAWSNewConfigFederatedNeedsTheTokenFile(t *testing.T) {
	a := AWSConfig{Credentials: AWSCredentials{RoleARN: testRoleARN, Region: "eu-west-1"}}
	_, err := a.NewAWSConfig(context.Background())
	require.ErrorIs(t, err, ErrNoIdentityToken)
}

func TestAWSNewConfigFederatedBuildsWithoutContactingAWS(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(file, []byte("jwt"), 0o600))
	ctx := WithIdentityTokenFile(context.Background(), file)

	a := AWSConfig{Credentials: AWSCredentials{RoleARN: testRoleARN, Region: "eu-west-1"}}
	cfg, err := a.NewAWSConfig(ctx)
	require.NoError(t, err)
	assert.Equal(t, "eu-west-1", cfg.Region)
	require.NotNil(t, cfg.Credentials)

	// Chaining a second role on top keeps working, through then_assume
	// and through the deprecated role a saved config may still carry.
	a.Credentials.ThenAssume = &AWSAssumeRole{RoleARN: "arn:aws:iam::210987654321:role/reader", ExternalID: "x"}
	cfg, err = a.NewAWSConfig(ctx)
	require.NoError(t, err)
	require.NotNil(t, cfg.Credentials)

	a.Credentials.ThenAssume = nil
	a.Credentials.Role = "arn:aws:iam::210987654321:role/reader"
	cfg, err = a.NewAWSConfig(ctx)
	require.NoError(t, err)
	require.NotNil(t, cfg.Credentials)
}

func TestAWSAssumeRolePrefersThenAssume(t *testing.T) {
	c := AWSCredentials{
		ThenAssume:     &AWSAssumeRole{RoleARN: "arn:aws:iam::210987654321:role/new", ExternalID: "new"},
		Role:           "",
		RoleExternalID: "",
	}
	arn, ext := c.assumeRole()
	assert.Equal(t, "arn:aws:iam::210987654321:role/new", arn)
	assert.Equal(t, "new", ext)

	legacy := AWSCredentials{Role: "arn:aws:iam::210987654321:role/old", RoleExternalID: "old"}
	arn, ext = legacy.assumeRole()
	assert.Equal(t, "arn:aws:iam::210987654321:role/old", arn)
	assert.Equal(t, "old", ext)
}

func TestAWSFederateChecksThenAssume(t *testing.T) {
	reader := "arn:aws:iam::210987654321:role/reader"
	cases := []struct {
		name  string
		creds AWSCredentials
		field string
	}{
		{"both the new and the deprecated field", AWSCredentials{RoleARN: testRoleARN, Region: "eu-west-1", ThenAssume: &AWSAssumeRole{RoleARN: reader}, Role: reader}, "then_assume"},
		{"external id without a role", AWSCredentials{RoleARN: testRoleARN, Region: "eu-west-1", ThenAssume: &AWSAssumeRole{ExternalID: "x"}}, "then_assume.role_arn"},
		{"not a role arn", AWSCredentials{RoleARN: testRoleARN, Region: "eu-west-1", ThenAssume: &AWSAssumeRole{RoleARN: "arn:aws:iam::210987654321:user/bob"}}, "then_assume.role_arn"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.creds.Federate(RawConfig{})
			var verrs ValidationErrors
			require.ErrorAs(t, err, &verrs)
			require.Len(t, verrs.Errors, 1)
			assert.Equal(t, tc.field, verrs.Errors[0].Field)
		})
	}

	ok := AWSCredentials{RoleARN: testRoleARN, Region: "eu-west-1", ThenAssume: &AWSAssumeRole{RoleARN: reader, ExternalID: "x"}}
	require.NoError(t, ok.Federate(RawConfig{}))
}
