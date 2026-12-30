package awsread

import (
	"regexp"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
)

var (
	regionShape   = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]{1,2}$`)
	roleARNShape  = regexp.MustCompile(`^arn:aws(-[a-z]+)*:iam::[0-9]{12}:role/[A-Za-z0-9_+=,.@/-]{1,512}$`)
	externalShape = regexp.MustCompile(`^[A-Za-z0-9_+=,.@:/-]+$`)
	profileShape  = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,128}$`)
	keyIDShape    = regexp.MustCompile(`^[A-Za-z0-9]{16,128}$`)
)

func check(shape *regexp.Regexp, what string) func(string) string {
	return func(v string) string {
		if !shape.MatchString(strings.TrimSpace(v)) {
			return "is not " + what
		}
		return ""
	}
}

// checkExternalID takes what AssumeRole takes: 2 to 1224 characters from its
// set. The length is checked apart, as a regexp repeat stops at 1000.
func checkExternalID(v string) string {
	v = strings.TrimSpace(v)
	if len(v) < 2 || len(v) > 1224 || !externalShape.MatchString(v) {
		return "is not a valid external id"
	}
	return ""
}

// Settings are the settings every AWS connector takes.
func Settings() []connector.Field {
	return []connector.Field{
		{Name: SettingRegions, Required: true, List: true, Check: check(regionShape, "an AWS region such as us-east-1")},
		{Name: SettingRoleARN, Check: check(roleARNShape, "an IAM role ARN")},
		{Name: SettingExternalID, Check: checkExternalID},
		{Name: SettingProfile, Check: check(profileShape, "a profile name")},
	}
}

// CredentialForms is the one credential form AWS connectors take. The key is
// whole or not given: an empty credential means the default credential chain
// (Ambient), and half a key is refused.
func CredentialForms() []connector.CredentialForm {
	return []connector.CredentialForm{{
		Name: FormAccessKey,
		Fields: []connector.Field{
			{Name: FieldAccessKeyID, Required: true, Check: check(keyIDShape, "an access key id")},
			{Name: FieldSecretAccessKey, Required: true},
			{Name: FieldSessionToken},
		},
	}}
}

// Probes are the local signals that say AWS is in use here: a key, a profile,
// the shared files, and the variables that offer a role.
func Probes() []connector.Probe {
	return append([]connector.Probe{
		{Kind: connector.ProbeEnv, Name: "AWS_ACCESS_KEY_ID"},
		{Kind: connector.ProbeEnv, Name: "AWS_PROFILE"},
		{Kind: connector.ProbeFile, Name: "~/.aws/credentials"},
		{Kind: connector.ProbeFile, Name: "~/.aws/config"},
	}, RoleProbes()...)
}

// RoleProbes are the variables that offer a role: to an ECS task, to a pod or
// another container, and to a pod through a web identity.
func RoleProbes() []connector.Probe {
	return []connector.Probe{
		{Kind: connector.ProbeEnv, Name: "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI"},
		{Kind: connector.ProbeEnv, Name: "AWS_CONTAINER_CREDENTIALS_FULL_URI"},
		{Kind: connector.ProbeEnv, Name: "AWS_WEB_IDENTITY_TOKEN_FILE"},
	}
}

// Detect reads local signals only and never calls AWS. It reads no credential
// file: the files of Probes are the detection layer's. A credential comes only
// from AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY (and AWS_SESSION_TOKEN), or
// the older AWS_ACCESS_KEY and AWS_SECRET_KEY the SDK also reads. A part of a
// key is given as it is, so it is refused as incomplete and the
// default chain never passes over it to another identity. A role is only
// noticed, by the name of the variable that offers it.
// The profile setting is AWS_PROFILE. The region is AWS_REGION,
// AWS_DEFAULT_REGION, or the profile's region in the shared config file.
// From names the variable, never a value.
func Detect(env connector.Env) connector.Availability {
	var av connector.Availability
	get := func(name string) string {
		v, _ := env.Getenv(name)
		return strings.TrimSpace(v)
	}
	for _, p := range Probes() {
		// The file probes are the detection layer's: it checks them itself,
		// so no credential file is read here only to learn that it exists.
		if p.Kind == connector.ProbeEnv && get(p.Name) != "" {
			av.Signals = append(av.Signals, p)
		}
	}
	av.Detected = len(av.Signals) > 0
	settings := map[string]string{}
	profile := get("AWS_PROFILE")
	if profile != "" && profileShape.MatchString(profile) {
		settings[SettingProfile] = profile
	}
	// The names the SDK reads, in its order.
	key := map[string]string{}
	take := func(field string, names ...string) {
		for _, name := range names {
			if v := get(name); v != "" {
				key[field] = v
				if av.From == "" {
					av.From = name
				}
				return
			}
		}
	}
	take(FieldAccessKeyID, "AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY")
	take(FieldSecretAccessKey, "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY")
	take(FieldSessionToken, "AWS_SESSION_TOKEN")
	if len(key) > 0 {
		av.Credential, av.Detected = key, true
	}
	region := envRegion(get)
	if region == "" {
		region = profileRegion(env, profile)
	}
	if regionShape.MatchString(region) {
		settings[SettingRegions] = region
	}
	if len(settings) > 0 {
		av.Settings = settings
	}
	return av
}

// envRegion is the region the AWS variables name, or "".
func envRegion(get func(string) string) string {
	if region := get("AWS_REGION"); region != "" {
		return region
	}
	return get("AWS_DEFAULT_REGION")
}

func expand(env connector.Env, path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return strings.TrimRight(env.Home, `/\`) + "/" + rest
	}
	return path
}

// profileRegion reads region from a profile of the shared config file.
func profileRegion(env connector.Env, profile string) string {
	path, _ := env.Getenv("AWS_CONFIG_FILE")
	if strings.TrimSpace(path) == "" {
		path = expand(env, "~/.aws/config")
	}
	data, err := env.ReadFile(path)
	if err != nil {
		return ""
	}
	if profile == "" {
		profile = "default"
	}
	want := "profile " + profile
	if profile == "default" {
		want = "default"
	}
	in := false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";"):
		case strings.HasPrefix(line, "["):
			name := strings.TrimSpace(strings.Trim(line, "[]"))
			in = strings.Join(strings.Fields(name), " ") == want
		case in:
			if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == "region" {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}
