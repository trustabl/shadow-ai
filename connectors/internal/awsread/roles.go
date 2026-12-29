package awsread

import (
	"context"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/ec2rolecreds"
	"github.com/aws/aws-sdk-go-v2/credentials/endpointcreds"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"

	"github.com/trustabl/shadow-ai/connector"
)

// This file is how AWS is read with a role only, as the Docker image does it.
// AWS Marketplace takes no container that asks for AWS credentials, so there
// an AWS connector takes no key, no profile and nothing from an AWS file.

// AmbientRole names what an AWS connector reads as when it reads with a role
// only (connector.Spec.Ambient).
const AmbientRole = "IAM role of this task, pod or instance"

// whyRolesOnly says why a key or a profile is not used
// (connector.Refusal.Why).
const whyRolesOnly = "this image reads AWS with an IAM role only"

// taskRoleHost is where ECS gives a task its role. A variable so a test can
// stand in for it.
var taskRoleHost = "http://169.254.170.2"

// roleHosts are the addresses that give a role to an ECS task and to an EKS
// pod.
var roleHosts = []netip.Addr{
	netip.MustParseAddr("169.254.170.2"),
	netip.MustParseAddr("169.254.170.23"),
	netip.MustParseAddr("fd00:ec2::23"),
}

// instanceHosts are the addresses that give a role to an EC2 instance.
var instanceHosts = []netip.Addr{
	netip.MustParseAddr("169.254.169.254"),
	netip.MustParseAddr("fd00:ec2::254"),
}

// RolesOnly gives the Info of an AWS connector that reads with a role only. It
// takes no key and no profile, and names every way a person may give one.
func RolesOnly(info connector.Info) connector.Info {
	info.Spec.Settings = slices.DeleteFunc(slices.Clone(info.Spec.Settings), func(f connector.Field) bool { return f.Name == SettingProfile })
	info.Spec.Credentials = nil
	info.Spec.Ambient = AmbientRole
	info.Spec.Refuses = keysAndProfiles()
	info.Probes = RoleProbes()
	return info
}

// keysAndProfiles is what a connector that reads with a role only does not use:
// the fields of a key and a profile, and the variables and files the AWS SDK
// takes one from.
func keysAndProfiles() connector.Refusal {
	r := connector.Refusal{
		Fields: []string{FieldAccessKeyID, FieldSecretAccessKey, FieldSessionToken, SettingProfile},
		Why:    whyRolesOnly,
	}
	for _, name := range []string{
		"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY", "AWS_SESSION_TOKEN",
		"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_SHARED_CREDENTIALS_FILE", "AWS_CONFIG_FILE",
	} {
		r.Signs = append(r.Signs, connector.Probe{Kind: connector.ProbeEnv, Name: name})
	}
	for _, name := range []string{"~/.aws/credentials", "~/.aws/config"} {
		r.Signs = append(r.Signs, connector.Probe{Kind: connector.ProbeFile, Name: name})
	}
	return r
}

// RoleAuthFrom is AuthFrom for a connector that reads with a role only. An
// input that holds a key or a profile is refused.
func RoleAuthFrom(in connector.Input) (Auth, error) { return authFrom(in, true) }

// keyGiven is the problem when a key or a profile was given to a connector
// that reads with a role only: the role does not stand in for it.
func keyGiven() error {
	return connector.Problemf(connector.CodeNotConnected, "%s, and a key or a profile was given", whyRolesOnly)
}

// DetectRole is Detect for a connector that reads with a role only. It looks
// at the variables that offer a role, by name, and at those that name a
// region. It takes no key and no profile, and reads no file.
func DetectRole(env connector.Env) connector.Availability {
	var av connector.Availability
	get := func(name string) string {
		v, _ := env.Getenv(name)
		return strings.TrimSpace(v)
	}
	for _, p := range RoleProbes() {
		if get(p.Name) != "" {
			av.Signals = append(av.Signals, p)
		}
	}
	av.Detected = len(av.Signals) > 0
	if region := envRegion(get); regionShape.MatchString(region) {
		av.Settings = map[string]string{SettingRegions: region}
	}
	return av
}

// roleConfig is the AWS configuration that signs with the role this task, pod
// or instance has. The SDK's own chain is never asked: it takes a key from a
// variable or a shared file before it looks for a role. The SDK's config is
// loaded only for how AWS is reached, such as AWS_CA_BUNDLE, and with no
// shared file.
func roleConfig(ctx context.Context, a Auth) (aws.Config, error) {
	unusable := connector.Problemf(connector.CodeNotConnected, "the AWS configuration here could not be loaded: check the variables that give the role")
	env, err := config.NewEnvConfig()
	if err != nil {
		return aws.Config{}, unusable
	}
	// Detection does not run a source that was given one. This holds for any
	// other caller. A blank variable gives nothing, as in detection.
	if strings.TrimSpace(env.Credentials.AccessKeyID+env.Credentials.SecretAccessKey+env.SharedConfigProfile) != "" {
		return aws.Config{}, keyGiven()
	}
	base, err := config.LoadDefaultConfig(ctx,
		config.WithRegion(a.Region),
		config.WithHTTPClient(httpClient()),
		// Not nil: nil means the files in the home folder.
		config.WithSharedConfigFiles([]string{}),
		config.WithSharedCredentialsFiles([]string{}),
		// An identity that is given keeps the SDK from looking for one.
		config.WithCredentialsProvider(aws.AnonymousCredentials{}),
	)
	if err != nil {
		if ctx.Err() != nil {
			return aws.Config{}, ctx.Err()
		}
		return aws.Config{}, unusable
	}
	base.Credentials = nil
	role, err := offeredRole(env, base, a)
	if err != nil {
		return aws.Config{}, err
	}
	base.Credentials = aws.NewCredentialsCache(role)
	return base, nil
}

// offeredRole gives the credentials of the role this process is offered, in
// the order the SDK looks: a pod's web identity, the address ECS or EKS names
// for a task or a pod, and then the instance. The first one offered is the
// one: when it fails, no other role stands in for it.
func offeredRole(env config.EnvConfig, base aws.Config, a Auth) (aws.CredentialsProvider, error) {
	switch {
	case env.WebIdentityTokenFilePath != "":
		if env.RoleARN == "" {
			return nil, connector.Problemf(connector.CodeNotConnected, "AWS_WEB_IDENTITY_TOKEN_FILE is set without AWS_ROLE_ARN, the role it is for")
		}
		return stscreds.NewWebIdentityRoleProvider(a.sts(base), env.RoleARN, stscreds.IdentityTokenFile(env.WebIdentityTokenFilePath),
			func(o *stscreds.WebIdentityRoleOptions) { o.RoleSessionName = env.RoleSessionName }), nil
	case env.ContainerCredentialsRelativePath != "":
		return containerRole("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", taskRoleHost+env.ContainerCredentialsRelativePath, env.ContainerAuthorizationToken)
	case env.ContainerCredentialsEndpoint != "":
		return containerRole("AWS_CONTAINER_CREDENTIALS_FULL_URI", env.ContainerCredentialsEndpoint, env.ContainerAuthorizationToken)
	case env.EC2IMDSEndpoint != "" && !givesRoles(env.EC2IMDSEndpoint, instanceHosts):
		return nil, connector.Problemf(connector.CodeNotConnected, "AWS_EC2_METADATA_SERVICE_ENDPOINT does not name an address where EC2 gives a role")
	}
	return ec2rolecreds.New(func(o *ec2rolecreds.Options) { o.Client = imds.NewFromConfig(base) }), nil
}

// containerRole gives the credentials of the role that ECS or EKS offers at
// address, which variable names. The token that EKS puts in a file is read
// again each time, as it changes.
func containerRole(variable, address, token string) (aws.CredentialsProvider, error) {
	if !givesRoles(address, roleHosts) {
		return nil, connector.Problemf(connector.CodeNotConnected, "%s does not name an address where ECS or EKS gives a role", variable)
	}
	return endpointcreds.New(address, func(o *endpointcreds.Options) {
		o.HTTPClient = awshttp.NewBuildableClient().WithTimeout(roleTimeout)
		o.AuthorizationToken = token
		if file := os.Getenv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE"); file != "" {
			o.AuthorizationTokenProvider = endpointcreds.TokenProviderFunc(func() (string, error) {
				content, err := os.ReadFile(file)
				return string(content), err
			})
		}
	}), nil
}

// givesRoles is true for an address on this machine, and on hosts, where AWS
// gives a role. The SDK also takes other addresses. A task, a pod or an
// instance never gets its role from one, so what another host hands out is not
// used.
func givesRoles(address string, hosts []netip.Addr) bool {
	u, err := url.Parse(address)
	if err != nil || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if strings.EqualFold(u.Hostname(), "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return err == nil && (ip.IsLoopback() || slices.Contains(hosts, ip))
}
