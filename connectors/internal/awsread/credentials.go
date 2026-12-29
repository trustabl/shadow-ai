package awsread

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/endpointcreds"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"

	"github.com/trustabl/shadow-ai/connector"
)

// The settings and the credential form AWS connectors take.
const (
	SettingRegions    = "regions"
	SettingRoleARN    = "role_arn"
	SettingExternalID = "external_id"
	SettingProfile    = "profile"

	FormAccessKey = "access_key"

	FieldAccessKeyID     = "access_key_id"
	FieldSecretAccessKey = "secret_access_key"
	FieldSessionToken    = "session_token"
)

// Ambient names what an AWS connector reads as when no key is given
// (connector.Spec.Ambient).
const Ambient = "AWS default credential chain"

// roleTimeout is how long one request to the address that gives a task or a
// pod its role may take. The address is on the host, so an answer is quick or
// never comes. A variable so a test can shorten it.
var roleTimeout = 5 * time.Second

// roleSessionName is the name the assumed role's session carries in the
// customer's audit trail.
const roleSessionName = "trustabl-discover"

// Auth is who a connector reads as.
type Auth struct {
	// Region is where the role is assumed and the default chain is asked.
	Region string
	// Profile names a profile of the shared config when the default chain is
	// used.
	Profile             string
	RoleARN, ExternalID string
	// AccessKeyID, SecretAccessKey and SessionToken are a key given by hand.
	// All empty means the default chain.
	AccessKeyID, SecretAccessKey, SessionToken string
	// RolesOnly reads as the role this task, pod or instance has, and as
	// nothing else (roleConfig). A key or a profile is then refused.
	RolesOnly bool
	// STSEndpoint replaces STS's base URL, for a test.
	STSEndpoint string
}

// sts is a client for STS that signs as cfg does.
func (a Auth) sts(cfg aws.Config) *sts.Client {
	return sts.NewFromConfig(cfg, func(o *sts.Options) {
		if a.STSEndpoint != "" {
			o.BaseEndpoint = aws.String(a.STSEndpoint)
		}
	})
}

// AuthFrom reads who to read as from a pass's input. The region is the first
// of the regions setting. Half a key is refused, naming the field.
func AuthFrom(in connector.Input) (Auth, error) { return authFrom(in, false) }

func authFrom(in connector.Input, rolesOnly bool) (Auth, error) {
	a := Auth{
		RolesOnly:       rolesOnly,
		Profile:         strings.TrimSpace(in.Settings[SettingProfile]),
		RoleARN:         strings.TrimSpace(in.Settings[SettingRoleARN]),
		ExternalID:      strings.TrimSpace(in.Settings[SettingExternalID]),
		AccessKeyID:     strings.TrimSpace(in.Credential[FieldAccessKeyID]),
		SecretAccessKey: strings.TrimSpace(in.Credential[FieldSecretAccessKey]),
		SessionToken:    strings.TrimSpace(in.Credential[FieldSessionToken]),
		STSEndpoint:     in.Endpoint("sts", ""),
	}
	regions := in.List(SettingRegions)
	if len(regions) == 0 {
		return Auth{}, connector.Problemf(connector.CodeNotConnected, "the %s setting names no region", SettingRegions)
	}
	a.Region = regions[0]
	if err := checkKey(a); err != nil {
		return Auth{}, err
	}
	return a, nil
}

func checkKey(a Auth) error {
	if a.RolesOnly {
		if a.AccessKeyID != "" || a.SecretAccessKey != "" || a.SessionToken != "" || a.Profile != "" {
			return keyGiven()
		}
		return nil
	}
	switch {
	case a.AccessKeyID != "" && a.SecretAccessKey == "":
		return connector.Problemf(connector.CodeNotConnected, "the access key needs its %s too", FieldSecretAccessKey)
	case a.AccessKeyID == "" && a.SecretAccessKey != "":
		return connector.Problemf(connector.CodeNotConnected, "the access key needs its %s too", FieldAccessKeyID)
	case a.AccessKeyID == "" && a.SessionToken != "":
		return connector.Problemf(connector.CodeNotConnected, "a %s needs the access key it belongs to", FieldSessionToken)
	}
	return nil
}

// Credentials gives the identity's credentials.
//
// The base identity is the key when one is given, else the default chain of the
// AWS SDK, with the profile when one is named. With RolesOnly it is the role
// this task, pod or instance has. With a role to assume, the base identity
// assumes it. Without one, a base identity that is not a key is first checked
// with STS GetCallerIdentity. The credentials are tried before they are given
// back, so a bad one fails here, not on the first read.
//
// Every error is a *connector.Problem that names no value. A credential the
// chain does not find or STS does not accept is CodeNotConnected. An
// AssumeRole refusal is CodeCredentialRefused.
func Credentials(ctx context.Context, a Auth) (aws.CredentialsProvider, error) {
	if err := checkKey(a); err != nil {
		return nil, err
	}
	if a.Region == "" {
		return nil, connector.Problemf(connector.CodeNotConnected, "no AWS region was named")
	}
	keyed := a.AccessKeyID != ""
	var base aws.Config
	if a.RolesOnly {
		var err error
		if base, err = roleConfig(ctx, a); err != nil {
			return nil, err
		}
	} else if keyed {
		base = aws.Config{
			Region:      a.Region,
			Credentials: aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(a.AccessKeyID, a.SecretAccessKey, a.SessionToken)),
			HTTPClient:  httpClient(),
		}
	} else {
		opts := []func(*config.LoadOptions) error{
			config.WithRegion(a.Region),
			config.WithHTTPClient(httpClient()),
			// The SDK bounds the instance metadata address itself, in under a
			// second a try. It sets no limit on the address of a task's role.
			config.WithEndpointCredentialOptions(func(o *endpointcreds.Options) {
				o.HTTPClient = awshttp.NewBuildableClient().WithTimeout(roleTimeout)
			}),
		}
		if a.Profile != "" {
			opts = append(opts, config.WithSharedConfigProfile(a.Profile))
		}
		var err error
		if base, err = config.LoadDefaultConfig(ctx, opts...); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, connector.Problemf(connector.CodeNotConnected, "the AWS configuration here could not be loaded: check the profile, or the variables that give the role")
		}
		if usesCredentialProcess(base, a.Profile != "") {
			return nil, connector.Problemf(connector.CodeNotConnected,
				"the profile runs a credential_process, which is not run here; export its credentials with: aws configure export-credentials --format env")
		}
	}
	base.RetryMaxAttempts = 3
	stsClient := a.sts(base)

	if !keyed {
		if _, err := base.Credentials.Retrieve(ctx); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, a.chainFailure(err)
		}
	}
	if a.RoleARN != "" {
		provider := aws.NewCredentialsCache(stscreds.NewAssumeRoleProvider(stsClient, a.RoleARN, func(o *stscreds.AssumeRoleOptions) {
			o.RoleSessionName = roleSessionName
			if a.ExternalID != "" {
				o.ExternalID = aws.String(a.ExternalID)
			}
		}))
		if _, err := provider.Retrieve(ctx); err != nil {
			return nil, assumeFailure(ctx, err)
		}
		return provider, nil
	}
	if keyed {
		return base.Credentials, nil
	}
	if _, err := stsClient.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{}); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if stsFailureKind(err) == failRefused {
			return nil, a.notAccepted()
		}
		return nil, stsOutage(err, "check the credential")
	}
	return base.Credentials, nil
}

// chainFailure is the problem when the default chain, or the role offered with
// RolesOnly, gives no credential. The chain may have asked STS for a role's, as
// for a pod's web identity or a profile that assumes a role, and then what STS
// did is the problem. STS was not asked when the credential to ask it with was
// not found: the call then failed on another service's call, or on getting its
// identity.
func (a Auth) chainFailure(err error) error {
	var last *smithy.OperationError
	for op := (*smithy.OperationError)(nil); errors.As(err, &op); err = op.Err {
		last = op
	}
	if last != nil && last.Service() == sts.ServiceID && !strings.Contains(err.Error(), "get identity: ") {
		if stsFailureKind(err) == failRefused {
			return a.notAccepted()
		}
		return stsOutage(err, "sign in with the role")
	}
	if a.RolesOnly {
		return connector.Problemf(connector.CodeNotConnected, "no IAM role was found: give this task, pod or instance a role")
	}
	return connector.Problemf(connector.CodeNotConnected,
		"the %s found no credential: give this task, pod or instance a role, sign in to the profile again, or set an access key for this source", Ambient)
}

func (a Auth) notAccepted() error {
	if a.RolesOnly {
		return connector.Problemf(connector.CodeNotConnected, "AWS did not accept the %s: check the role and who may use it", AmbientRole)
	}
	return connector.Problemf(connector.CodeNotConnected,
		"AWS did not accept the identity the %s found: check the role or the profile it comes from", Ambient)
}

func assumeFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if stsFailureKind(err) == failRefused {
		return connector.Problemf(connector.CodeCredentialRefused, "AWS refused to let the identity assume the role")
	}
	return stsOutage(err, "assume the role")
}

// The ways an STS call fails.
const (
	// failRefused is an answer in the 4xx range: the credential, the role or
	// the permission was refused.
	failRefused = iota
	// failProvider is an answer in the 5xx range.
	failProvider
	// failTransport is no answer: the network, a timeout or a bad certificate.
	failTransport
	// failThrottled is a 4xx answer whose AWS error code says it is throttling.
	failThrottled
)

// stsFailureKind sorts an STS error by the status AWS answered with, and by
// whether it answered at all.
func stsFailureKind(err error) int {
	var resp interface{ HTTPStatusCode() int }
	if !errors.As(err, &resp) || resp.HTTPStatusCode() == 0 {
		return failTransport
	}
	if resp.HTTPStatusCode() >= 500 {
		return failProvider
	}
	var api smithy.APIError
	if errors.As(err, &api) && throttled[api.ErrorCode()] {
		return failThrottled
	}
	return failRefused
}

// stsOutage is the problem for an STS call that got no usable answer: nothing
// answered (unreachable), AWS answered with a server error (provider_error), or
// it is throttling (rate_limited).
// It names neither the error nor its text.
func stsOutage(err error, doing string) error {
	if stsFailureKind(err) == failThrottled {
		return connector.Problemf(connector.CodeRateLimited, "AWS is throttling the request to %s", doing)
	}
	if stsFailureKind(err) == failProvider {
		return connector.Problemf(connector.CodeProviderError, "AWS answered with a server error when asked to %s", doing)
	}
	return connector.Problemf(connector.CodeUnreachable, "AWS could not be reached to %s", doing)
}

// usesCredentialProcess reports whether the chain would run a credential_process:
// the profile in use, or one it names as its source, holds one. An environment
// key, or a web identity, wins over the profile unless a profile was named
// outright, so then no process runs.
func usesCredentialProcess(cfg aws.Config, profileNamed bool) bool {
	var shared *config.SharedConfig
	envWins := false
	for _, s := range cfg.ConfigSources {
		switch c := s.(type) {
		case config.EnvConfig:
			envWins = envWins || c.Credentials.HasKeys() || c.WebIdentityTokenFilePath != ""
		case *config.EnvConfig:
			envWins = envWins || c.Credentials.HasKeys() || c.WebIdentityTokenFilePath != ""
		case config.SharedConfig:
			if shared == nil {
				cp := c
				shared = &cp
			}
		case *config.SharedConfig:
			if shared == nil {
				shared = c
			}
		}
	}
	if envWins && !profileNamed {
		return false
	}
	for depth := 0; shared != nil && depth < 16; depth++ {
		if shared.CredentialProcess != "" {
			return true
		}
		shared = shared.Source
	}
	return false
}

// httpClient is the client the SDK sends with (STS and the default chain's
// providers), bounded in time. It is the SDK's own buildable client, because
// the SDK adds the AWS_CA_BUNDLE certificates to that type only, and refuses to
// load its config when the variable is set and the client is another type. It
// follows a 307 or 308 only (the method kept), and drops the session token
// when the host changes, as Go drops the signature. The service calls go
// through Client, which follows no redirect.
func httpClient() *awshttp.BuildableClient {
	return awshttp.NewBuildableClient().WithTimeout(30 * time.Second)
}
