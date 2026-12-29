package svcconfig

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"infrapilot/internal/store"
)

func sp(s string) *string { return &s }
func ip(i int) *int       { return &i }

func TestValidateGood(t *testing.T) {
	cases := map[string]store.ServiceSettings{
		"zero":       {},
		"root dot":   {RootDirectory: sp(".")},
		"root empty": {RootDirectory: sp("")},
		"full": {
			RootDirectory:      sp("apps/api"),
			Builder:            sp("railpack"),
			DockerfilePath:     sp("docker/Dockerfile.prod"),
			BuildCommand:       sp("npm run build\nnpm run lint"),
			StartCommand:       sp("node server.js"),
			PreDeployCommand:   sp("npm run migrate && echo ok"),
			HealthcheckPath:    sp("/healthz?full=1"),
			HealthcheckTimeout: ip(600),
			RestartPolicy:      "never",
			RestartMaxRetries:  ip(0),
			TargetPort:         ip(65535),
		},
		"builder auto":       {Builder: sp("auto")},
		"builder dockerfile": {Builder: sp("dockerfile")},
		"policy always":      {RestartPolicy: "always"},
		"policy on_failure":  {RestartPolicy: "on_failure"},
		"retries 100":        {RestartMaxRetries: ip(100)},
		"timeout 1":          {HealthcheckTimeout: ip(1)},
		"port 1":             {TargetPort: ip(1)},
		"root with dots":     {RootDirectory: sp("a/..b/c..")},
		"root non-ascii":     {RootDirectory: sp("apps/ünïcødé")},
		"root space":         {RootDirectory: sp("my app/web")},
		"root inner dash":    {RootDirectory: sp("apps/web-ui")},
		"command 4096":       {StartCommand: sp(strings.Repeat("x", 4096))},
		"root 255":           {RootDirectory: sp(strings.Repeat("a", 255))},
		"healthcheck 512":    {HealthcheckPath: sp("/" + strings.Repeat("a", 511))},
	}
	for name, s := range cases {
		t.Run(name, func(t *testing.T) {
			if err := Validate(s); err != nil {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
}

func TestValidateBad(t *testing.T) {
	cases := []struct {
		name  string
		s     store.ServiceSettings
		field string
	}{
		{"root dotdot", store.ServiceSettings{RootDirectory: sp("../x")}, "rootDirectory"},
		{"root inner dotdot", store.ServiceSettings{RootDirectory: sp("a/../../x")}, "rootDirectory"},
		{"root dotdot that cleans inside", store.ServiceSettings{RootDirectory: sp("a/../b")}, "rootDirectory"},
		{"root bare dotdot", store.ServiceSettings{RootDirectory: sp("..")}, "rootDirectory"},
		{"root absolute", store.ServiceSettings{RootDirectory: sp("/etc")}, "rootDirectory"},
		{"root backslash dotdot", store.ServiceSettings{RootDirectory: sp(`..\x`)}, "rootDirectory"},
		{"root NUL", store.ServiceSettings{RootDirectory: sp("a\x00b")}, "rootDirectory"},
		{"root too long", store.ServiceSettings{RootDirectory: sp(strings.Repeat("a", 256))}, "rootDirectory"},
		{"root control char", store.ServiceSettings{RootDirectory: sp("a\nb")}, "rootDirectory"},
		// SEC-3: invalid UTF-8, non-printable runes, a leading '-'.
		{"root invalid utf8", store.ServiceSettings{RootDirectory: sp("a\xffb")}, "rootDirectory"},
		{"root C1", store.ServiceSettings{RootDirectory: sp("a\u0085b")}, "rootDirectory"},
		{"root bidi", store.ServiceSettings{RootDirectory: sp("\u202ea")}, "rootDirectory"},
		{"root zero width", store.ServiceSettings{RootDirectory: sp("a\u200bb")}, "rootDirectory"},
		{"root line separator", store.ServiceSettings{RootDirectory: sp("a\u2028b")}, "rootDirectory"},
		{"root DEL", store.ServiceSettings{RootDirectory: sp("a\x7fb")}, "rootDirectory"},
		{"root dash", store.ServiceSettings{RootDirectory: sp("-f")}, "rootDirectory"},
		{"root double dash", store.ServiceSettings{RootDirectory: sp("--help")}, "rootDirectory"},
		{"root inner dash element", store.ServiceSettings{RootDirectory: sp("apps/-x")}, "rootDirectory"},
		{"root dot slash dash", store.ServiceSettings{RootDirectory: sp("./-x")}, "rootDirectory"},
		{"dockerfile dash", store.ServiceSettings{DockerfilePath: sp("-f")}, "dockerfilePath"},
		{"dockerfile invalid utf8", store.ServiceSettings{DockerfilePath: sp("Docker\xfffile")}, "dockerfilePath"},
		{"dockerfile bidi", store.ServiceSettings{DockerfilePath: sp("Dockerfile\u202e")}, "dockerfilePath"},
		{"dockerfile dotdot", store.ServiceSettings{DockerfilePath: sp("../Dockerfile")}, "dockerfilePath"},
		{"dockerfile absolute", store.ServiceSettings{DockerfilePath: sp("/Dockerfile")}, "dockerfilePath"},
		{"dockerfile empty", store.ServiceSettings{DockerfilePath: sp("")}, "dockerfilePath"},
		{"dockerfile dot", store.ServiceSettings{DockerfilePath: sp(".")}, "dockerfilePath"},
		{"build NUL", store.ServiceSettings{BuildCommand: sp("a\x00")}, "buildCommand"},
		{"build too long", store.ServiceSettings{BuildCommand: sp(strings.Repeat("x", 4097))}, "buildCommand"},
		{"start newline", store.ServiceSettings{StartCommand: sp("a\nb")}, "startCommand"},
		{"start CR", store.ServiceSettings{StartCommand: sp("a\rb")}, "startCommand"},
		{"start too long", store.ServiceSettings{StartCommand: sp(strings.Repeat("x", 4097))}, "startCommand"},
		{"predeploy NUL", store.ServiceSettings{PreDeployCommand: sp("\x00")}, "preDeployCommand"},
		{"predeploy too long", store.ServiceSettings{PreDeployCommand: sp(strings.Repeat("x", 4097))}, "preDeployCommand"},
		{"health no slash", store.ServiceSettings{HealthcheckPath: sp("healthz")}, "healthcheckPath"},
		{"health empty", store.ServiceSettings{HealthcheckPath: sp("")}, "healthcheckPath"},
		{"health too long", store.ServiceSettings{HealthcheckPath: sp("/" + strings.Repeat("a", 512))}, "healthcheckPath"},
		{"health space", store.ServiceSettings{HealthcheckPath: sp("/a b")}, "healthcheckPath"},
		{"health non-ascii", store.ServiceSettings{HealthcheckPath: sp("/é")}, "healthcheckPath"},
		{"health control", store.ServiceSettings{HealthcheckPath: sp("/a\r\nHost: x")}, "healthcheckPath"},
		{"timeout 0", store.ServiceSettings{HealthcheckTimeout: ip(0)}, "healthcheckTimeout"},
		{"timeout 601", store.ServiceSettings{HealthcheckTimeout: ip(601)}, "healthcheckTimeout"},
		{"port 0", store.ServiceSettings{TargetPort: ip(0)}, "targetPort"},
		{"port 70000", store.ServiceSettings{TargetPort: ip(70000)}, "targetPort"},
		{"retries -1", store.ServiceSettings{RestartMaxRetries: ip(-1)}, "restartMaxRetries"},
		{"retries 101", store.ServiceSettings{RestartMaxRetries: ip(101)}, "restartMaxRetries"},
		{"policy unknown", store.ServiceSettings{RestartPolicy: "sometimes"}, "restartPolicy"},
		{"policy upper", store.ServiceSettings{RestartPolicy: "ALWAYS"}, "restartPolicy"},
		{"builder nixpacks", store.ServiceSettings{Builder: sp("nixpacks")}, "builder"},
		{"builder empty", store.ServiceSettings{Builder: sp("")}, "builder"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Validate(c.s)
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate = %v, want ErrInvalid", err)
			}
			if !strings.Contains(err.Error(), c.field) {
				t.Fatalf("error %q does not name %q", err, c.field)
			}
			var fe *FieldError
			if !errors.As(err, &fe) || fe.Field != c.field {
				t.Fatalf("error %v is not a FieldError for %q", err, c.field)
			}
		})
	}
}

// Error text never echoes the rejected value (commands can be long, and a
// user may have pasted a secret into one by mistake).
func TestValidateErrorDoesNotEchoValue(t *testing.T) {
	const sentinel = "s3cr3t-sentinel-value"
	err := Validate(store.ServiceSettings{StartCommand: sp("run " + sentinel + "\nmore")})
	if err == nil || strings.Contains(err.Error(), sentinel) {
		t.Fatalf("error %v echoes the value", err)
	}
	err = Validate(store.ServiceSettings{RootDirectory: sp("../" + sentinel)})
	if err == nil || strings.Contains(err.Error(), sentinel) {
		t.Fatalf("error %v echoes the value", err)
	}
}

// SEC-3 / STAFF-1: Normalize turns "" into nil for every optional string,
// whitespace-only commands into nil, and cleans the two paths.
func TestNormalize(t *testing.T) {
	cases := []struct {
		name string
		in   store.ServiceSettings
		want store.ServiceSettings
	}{
		{"zero", store.ServiceSettings{}, store.ServiceSettings{}},
		{"empty strings are unset", store.ServiceSettings{
			RootDirectory: sp(""), Builder: sp(""), DockerfilePath: sp(""),
			BuildCommand: sp(""), StartCommand: sp(""), PreDeployCommand: sp(""),
			HealthcheckPath: sp(""), Image: sp(""),
		}, store.ServiceSettings{}},
		{"blank commands are unset", store.ServiceSettings{
			BuildCommand: sp("  "), StartCommand: sp("\t"), PreDeployCommand: sp(" \n "),
		}, store.ServiceSettings{}},
		{"commands keep their content", store.ServiceSettings{
			BuildCommand: sp("  npm run build \n"), StartCommand: sp(" node x "),
		}, store.ServiceSettings{
			BuildCommand: sp("  npm run build \n"), StartCommand: sp(" node x "),
		}},
		{"root dot is unset", store.ServiceSettings{RootDirectory: sp(".")}, store.ServiceSettings{}},
		{"root dot slash is unset", store.ServiceSettings{RootDirectory: sp("./")}, store.ServiceSettings{}},
		{"root dot slash dot is unset", store.ServiceSettings{RootDirectory: sp("./.")}, store.ServiceSettings{}},
		{"root cleaned", store.ServiceSettings{RootDirectory: sp("./apps//api/")}, store.ServiceSettings{RootDirectory: sp("apps/api")}},
		{"root inner dot", store.ServiceSettings{RootDirectory: sp("a/./b")}, store.ServiceSettings{RootDirectory: sp("a/b")}},
		{"dockerfile cleaned", store.ServiceSettings{DockerfilePath: sp("./docker//Dockerfile")}, store.ServiceSettings{DockerfilePath: sp("docker/Dockerfile")}},
		{"dockerfile trailing dot", store.ServiceSettings{DockerfilePath: sp("x/.")}, store.ServiceSettings{DockerfilePath: sp("x")}},
		// "." is not a file: kept so Validate refuses it.
		{"dockerfile dot slash kept as dot", store.ServiceSettings{DockerfilePath: sp("./")}, store.ServiceSettings{DockerfilePath: sp(".")}},
		// A ".." element is left as is so Validate still refuses it
		// (path.Clean would turn a/../b into b).
		{"root dotdot untouched", store.ServiceSettings{RootDirectory: sp("a/../b")}, store.ServiceSettings{RootDirectory: sp("a/../b")}},
		{"dockerfile dotdot untouched", store.ServiceSettings{DockerfilePath: sp("./../x")}, store.ServiceSettings{DockerfilePath: sp("./../x")}},
		{"backslash dotdot untouched", store.ServiceSettings{RootDirectory: sp(`a\..\b`)}, store.ServiceSettings{RootDirectory: sp(`a\..\b`)}},
		{"others untouched", store.ServiceSettings{
			Builder: sp("railpack"), HealthcheckPath: sp("/h"), HealthcheckTimeout: ip(5),
			RestartPolicy: "always", RestartMaxRetries: ip(2), TargetPort: ip(80), Image: sp("x"),
		}, store.ServiceSettings{
			Builder: sp("railpack"), HealthcheckPath: sp("/h"), HealthcheckTimeout: ip(5),
			RestartPolicy: "always", RestartMaxRetries: ip(2), TargetPort: ip(80), Image: sp("x"),
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := c.in
			Normalize(&s)
			if !reflect.DeepEqual(s, c.want) {
				t.Fatalf("Normalize\n got %s\nwant %s", dump(s), dump(c.want))
			}
		})
	}
}

// Normalize replaces pointers; it never writes through the caller's strings.
func TestNormalizeDoesNotAlias(t *testing.T) {
	root := "./apps/"
	s := store.ServiceSettings{RootDirectory: &root}
	Normalize(&s)
	if root != "./apps/" || *s.RootDirectory != "apps" {
		t.Fatalf("root = %q, s.RootDirectory = %q", root, *s.RootDirectory)
	}
}

// Normalize then Validate refuses what cleaning would otherwise hide.
func TestNormalizeThenValidate(t *testing.T) {
	for _, p := range []string{"a/../b", "./../x", "/etc", "//etc", "./-f", "a/./-x"} {
		s := store.ServiceSettings{RootDirectory: sp(p)}
		Normalize(&s)
		if err := Validate(s); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%q: Validate(Normalize) = %v, want ErrInvalid", p, err)
		}
	}
}

func dump(s store.ServiceSettings) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// STAFF-3: Task 4 maps a rootDirectory FieldError to invalid_root_directory
// through the exported field name.
func TestRootDirectoryFieldName(t *testing.T) {
	err := Validate(store.ServiceSettings{RootDirectory: sp("../x")})
	var fe *FieldError
	if !errors.As(err, &fe) || fe.Field != FieldRootDirectory || FieldRootDirectory != "rootDirectory" {
		t.Fatalf("err = %v", err)
	}
}
