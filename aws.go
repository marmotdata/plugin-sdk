package pluginsdk

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"sigs.k8s.io/yaml"
)

type AWSCredentials struct {
	UseDefault bool           `json:"use_default,omitempty" description:"Use AWS credentials from environment or default profile (recommended)" default:"true"`
	ID         string         `json:"id,omitempty" description:"AWS access key ID"`
	Secret     string         `json:"secret,omitempty" description:"AWS secret access key" sensitive:"true"`
	Token      string         `json:"token,omitempty" description:"AWS session token" sensitive:"true"`
	Profile    string         `json:"profile,omitempty" description:"AWS profile to use from shared credentials file"`
	RoleARN    string         `json:"role_arn,omitempty" label:"Role ARN" description:"The IAM role Marmot signs in as with the pipeline's identity token. Its trust policy must name the Marmot issuer as an OIDC provider. Setting it means no keys are needed; region is then required"`
	Region     string         `json:"region,omitempty" description:"AWS region for services"`
	Endpoint   string         `json:"endpoint,omitempty" description:"Custom endpoint URL for AWS services" validate:"omitempty,url"`
	ThenAssume *AWSAssumeRole `json:"then_assume,omitempty" label:"Then assume role" description:"Optional. A second role to switch to after signing in, for example in another account that does not trust Marmot directly"`

	// Deprecated: use ThenAssume. Still read, as then_assume.role_arn
	// and then_assume.external_id, so saved configs keep working.
	Role           string `json:"role,omitempty" hidden:"true" description:"Deprecated: use then_assume.role_arn"`
	RoleExternalID string `json:"role_external_id,omitempty" hidden:"true" description:"Deprecated: use then_assume.external_id"`

	// SharedConfigFiles and SharedCredentialsFiles are the AWS config and credentials files a profile is read from, in place of the ones in the home directory. They are not settings: a plugin that runs sandboxed (see Brokered) has no home directory to read, so one that offers profiles takes the files' paths in settings of its own, declares those settings under permissions.files in its manifest and copies them here before calling NewAWSConfig. Outside a sandbox they are ignored.
	SharedConfigFiles      []string `json:"-"`
	SharedCredentialsFiles []string `json:"-"`
}

// AWSAssumeRole is a role assumed with AssumeRole on top of whatever the
// credentials signed in with: role_arn, static keys, a profile or the
// default chain. Only this step takes an external ID; AWS's web identity
// exchange has none.
type AWSAssumeRole struct {
	RoleARN    string `json:"role_arn,omitempty" label:"Role ARN" description:"IAM role to assume after signing in"`
	ExternalID string `json:"external_id,omitempty" label:"External ID" description:"Only if this role's trust policy requires one"`
}

// assumeRole is the role to assume on top of the sign-in, from
// then_assume or, in a config saved before it, from role and
// role_external_id.
func (c *AWSCredentials) assumeRole() (roleARN, externalID string) {
	if c.ThenAssume != nil && c.ThenAssume.RoleARN != "" {
		return c.ThenAssume.RoleARN, c.ThenAssume.ExternalID
	}
	return c.Role, c.RoleExternalID
}

// checkAssumeRole refuses a config that names a second role both ways,
// and a then_assume that is not a role.
func (c *AWSCredentials) checkAssumeRole() error {
	if c.ThenAssume == nil {
		return nil
	}
	if c.ThenAssume.RoleARN == "" {
		if c.ThenAssume.ExternalID != "" {
			return validationError("then_assume.role_arn", "then_assume.external_id needs then_assume.role_arn")
		}
		return nil
	}
	if c.Role != "" || c.RoleExternalID != "" {
		return validationError("then_assume", "set then_assume or the deprecated role and role_external_id, not both")
	}
	if !awsRoleARNPattern.MatchString(c.ThenAssume.RoleARN) {
		return validationError("then_assume.role_arn", "then_assume.role_arn must be an IAM role ARN: arn:aws:iam::<account>:role/<name>")
	}
	return nil
}

type AWSConfig struct {
	Credentials    AWSCredentials `json:"credentials" description:"AWS credentials configuration"`
	TagsToMetadata bool           `json:"tags_to_metadata,omitempty" group:"Discovery" description:"Convert AWS tags to Marmot metadata"`
	IncludeTags    []string       `json:"include_tags,omitempty" group:"Discovery" description:"List of AWS tags to include as metadata. By default, all tags are included."`
}

func (a *AWSConfig) Validate() error {
	return nil
}

// awsDefaultAudience is what an IAM OIDC identity provider expects as
// client id unless registered with another.
const awsDefaultAudience = "sts.amazonaws.com"

// awsSessionName names the assumed-role session. CloudTrail records the
// token's subject alongside it as SubjectFromWebIdentityToken.
const awsSessionName = "marmot"

var awsRoleARNPattern = regexp.MustCompile(`^arn:aws[a-zA-Z-]*:iam::[0-9]{12}:role/.+$`)

// Federate applies AWSCredentials.Federate to the embedded credentials.
func (a *AWSConfig) Federate(raw RawConfig) error {
	return a.Credentials.Federate(raw)
}

// Federated reports whether the credentials exchange a Marmot identity
// token rather than use keys, a profile or the default chain.
func (c *AWSCredentials) Federated() bool {
	return c.RoleARN != ""
}

// Federate checks the federation fields and derives the token audience
// into raw, the config Validate returns to the host. Call it from
// Validate after UnmarshalConfig. An audience alone is refused: it is
// the host's signal to mint, which only a role can exchange. A role
// excludes static keys and a profile: the point is to have none.
func (c *AWSCredentials) Federate(raw RawConfig) error {
	if err := c.checkAssumeRole(); err != nil {
		return err
	}
	audience := Audience(raw)
	if c.RoleARN == "" {
		if audience != "" {
			return validationError("audience", "audience needs role_arn; without a role the plugin uses the keys, profile or default chain it names")
		}
		return nil
	}
	if !awsRoleARNPattern.MatchString(c.RoleARN) {
		return validationError("role_arn", "role_arn must be an IAM role ARN: arn:aws:iam::<account>:role/<name>")
	}
	if c.ID != "" || c.Secret != "" || c.Token != "" || c.Profile != "" {
		return validationError("role_arn", "role_arn excludes static keys and a profile; a federated pipeline needs no key")
	}
	if c.Region == "" {
		return validationError("region", "region is required with role_arn; the STS exchange and the service calls are regional")
	}
	// Whatever audience the config asked with, the host mints for the one
	// STS expects; storing that keeps the config saying what happens.
	SetAudience(raw, awsDefaultAudience)
	return nil
}

// checkBrokered refuses every way of signing in that takes credentials from the machine the plugin runs on. A role assumed with Marmot's identity is not one of them: the token comes from the host for this pipeline alone, and its absence is reported where it is read. Nor is a profile read from files the plugin was given.
func (c *AWSCredentials) checkBrokered() error {
	switch {
	case c.RoleARN != "":
		return nil
	case c.Profile != "":
		if len(c.SharedConfigFiles) == 0 && len(c.SharedCredentialsFiles) == 0 {
			return ambientCredentials("profile reads a credentials file from the home directory, which a sandboxed plugin does not have; set id and secret, or use a plugin that takes the path of the AWS config file as a setting")
		}
		return nil
	case c.ID == "" || c.Secret == "":
		return ambientCredentials("the AWS default credential chain and the instance metadata service are not available; set id and secret")
	case c.UseDefault:
		return ambientCredentials("use_default takes the Marmot server's own AWS credentials; turn it off and keep id and secret")
	}
	return nil
}

var ErrEndpointNotFound = fmt.Errorf("endpoint not found")

func ExtractAWSConfig(rawConfig map[string]interface{}) (*AWSConfig, error) {
	var awsCfg AWSConfig
	configBytes, err := yaml.Marshal(rawConfig)
	if err != nil {
		return nil, fmt.Errorf("marshaling raw config: %w", err)
	}

	if err := yaml.Unmarshal(configBytes, &awsCfg); err != nil {
		return nil, fmt.Errorf("unmarshaling into AWSConfig: %w", err)
	}

	return &awsCfg, nil
}

// DetectAWSCredentials checks if AWS credentials are available from environment or config files
func DetectAWSCredentials(ctx context.Context) *AWSCredentialStatus {
	status := &AWSCredentialStatus{
		Available: false,
		Sources:   []string{},
	}

	if Brokered() {
		status.Error = ErrAmbientCredentials.Error()
		return status
	}

	if os.Getenv("AWS_ACCESS_KEY_ID") != "" && os.Getenv("AWS_SECRET_ACCESS_KEY") != "" {
		status.Available = true
		status.Sources = append(status.Sources, "environment variables")
	}

	homeDir, err := os.UserHomeDir()
	if err == nil {
		credsPath := filepath.Join(homeDir, ".aws", "credentials")
		if _, err := os.Stat(credsPath); err == nil {
			status.Available = true
			status.Sources = append(status.Sources, "credentials file (~/.aws/credentials)")
		}
	}

	if err == nil {
		configPath := filepath.Join(homeDir, ".aws", "config")
		if _, err := os.Stat(configPath); err == nil {
			if !contains(status.Sources, "credentials file (~/.aws/credentials)") {
				status.Available = true
				status.Sources = append(status.Sources, "config file (~/.aws/config)")
			}
		}
	}

	if os.Getenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI") != "" || os.Getenv("AWS_CONTAINER_CREDENTIALS_FULL_URI") != "" {
		status.Available = true
		status.Sources = append(status.Sources, "container credentials")
	}

	if status.Available {
		_, err := config.LoadDefaultConfig(ctx)
		if err != nil {
			status.Available = false
			status.Error = err.Error()
		}
	}

	return status
}

type AWSCredentialStatus struct {
	Available bool     `json:"available"`
	Sources   []string `json:"sources"`
	Error     string   `json:"error,omitempty"`
} // @name AWSCredentialStatus

func contains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

// NewAWSConfig builds the AWS configuration the credentials describe. In a plugin the host runs sandboxed (see Brokered) the requests go through the host and nothing is taken from the machine: the default chain, the instance metadata service and the home directory's profiles are refused with ErrAmbientCredentials. What works there is static keys, a role assumed with Marmot's identity when the manifest declares the workload_identity capability, and a profile from the files named in SharedConfigFiles and SharedCredentialsFiles, each optionally followed by then_assume. Roles are assumed at the Security Token Service, which the manifest allows by declaring the aws sign-in.
func (a *AWSConfig) NewAWSConfig(ctx context.Context) (aws.Config, error) {
	var opts []func(*config.LoadOptions) error

	if Brokered() {
		if err := a.Credentials.checkBrokered(); err != nil {
			return aws.Config{}, err
		}
		// Nothing is read from the machine: no shared files, no metadata service, and every request leaves through the host.
		opts = append(opts,
			config.WithHTTPClient(HTTPClient(ctx)),
			config.WithEC2IMDSClientEnableState(imds.ClientDisabled),
			config.WithSharedConfigFiles(append([]string{}, a.Credentials.SharedConfigFiles...)),
			config.WithSharedCredentialsFiles(append([]string{}, a.Credentials.SharedCredentialsFiles...)),
		)
	}

	if a.Credentials.Region != "" {
		opts = append(opts, config.WithRegion(a.Credentials.Region))
	}

	switch {
	case a.Credentials.RoleARN != "":
		// Federated: the default chain is not consulted, even if it
		// would resolve. The web identity provider goes in below, once
		// the config exists to build an STS client from.
		opts = append(opts, config.WithCredentialsProvider(aws.AnonymousCredentials{}))
	case a.Credentials.UseDefault || (a.Credentials.ID == "" && a.Credentials.Profile == ""):
		if a.Credentials.Profile != "" {
			opts = append(opts, config.WithSharedConfigProfile(a.Credentials.Profile))
		}
	default:
		if a.Credentials.ID != "" && a.Credentials.Secret != "" {
			provider := credentials.NewStaticCredentialsProvider(
				a.Credentials.ID,
				a.Credentials.Secret,
				a.Credentials.Token,
			)
			opts = append(opts, config.WithCredentialsProvider(provider))
		}

		if a.Credentials.Profile != "" {
			opts = append(opts, config.WithSharedConfigProfile(a.Credentials.Profile))
		}
	}

	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return aws.Config{}, fmt.Errorf("loading AWS config: %w", err)
	}

	if a.Credentials.RoleARN != "" {
		provider, err := a.federatedCredentials(ctx, cfg)
		if err != nil {
			return aws.Config{}, err
		}
		cfg.Credentials = provider
	}

	if roleARN, externalID := a.Credentials.assumeRole(); roleARN != "" {
		stsClient := sts.NewFromConfig(cfg)
		assumeRoleOpts := func(o *stscreds.AssumeRoleOptions) {
			if externalID != "" {
				o.ExternalID = aws.String(externalID)
			}
		}

		provider := stscreds.NewAssumeRoleProvider(stsClient, roleARN, assumeRoleOpts)
		cfg.Credentials = aws.NewCredentialsCache(provider)
	}

	if a.Credentials.Endpoint != "" {
		cfg.BaseEndpoint = aws.String(a.Credentials.Endpoint)
	}

	return cfg, nil
}

func ProcessAWSTags(tagsToMetadata bool, includeTags []string, tags map[string]string) map[string]interface{} {
	metadata := make(map[string]interface{})

	if !tagsToMetadata || len(tags) == 0 {
		return metadata
	}

	for key, value := range tags {
		if len(includeTags) > 0 {
			included := false
			for _, includeTag := range includeTags {
				if key == includeTag {
					included = true
					break
				}
			}
			if !included {
				continue
			}
		}

		metadata[fmt.Sprintf("tag_%s", key)] = value
	}

	return metadata
}

func ShouldIncludeResource(name string, filter Filter) bool {
	if len(filter.Include) == 0 && len(filter.Exclude) == 0 {
		return true
	}

	for _, pattern := range filter.Exclude {
		matched, err := regexp.MatchString(pattern, name)
		if err == nil && matched {
			return false
		}
	}

	if len(filter.Include) == 0 {
		return true
	}

	for _, pattern := range filter.Include {
		matched, err := regexp.MatchString(pattern, name)
		if err == nil && matched {
			return true
		}
	}

	return false
}

// federatedCredentials returns a cached provider that exchanges the
// Marmot identity token the host left in IdentityTokenFile for the
// role's credentials, and reads the file again at every refresh.
// AssumeRoleWithWebIdentity is unsigned, so the STS client runs
// anonymously.
func (a *AWSConfig) federatedCredentials(ctx context.Context, cfg aws.Config) (aws.CredentialsProvider, error) {
	file, ok := IdentityTokenFile(ctx)
	if !ok {
		return nil, noIdentityToken()
	}
	stsCfg := cfg
	stsCfg.Credentials = aws.AnonymousCredentials{}
	provider := stscreds.NewWebIdentityRoleProvider(sts.NewFromConfig(stsCfg), a.Credentials.RoleARN, stscreds.IdentityTokenFile(file), func(o *stscreds.WebIdentityRoleOptions) {
		o.RoleSessionName = awsSessionName
	})
	return aws.NewCredentialsCache(provider), nil
}
