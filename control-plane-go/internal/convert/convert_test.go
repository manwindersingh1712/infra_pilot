package convert

import (
	"reflect"
	"strings"
	"testing"

	"infrapilot/internal/store"
	"infrapilot/internal/svcconfig"
)

func strp(s string) *string { return &s }
func intp(n int) *int       { return &n }

func legacy(typ string) store.Service {
	return store.Service{ID: "svc1", ServiceType: typ, Settings: store.ServiceSettings{
		Builder: strp("auto"), RestartPolicy: "on_failure", RestartMaxRetries: intp(10)}}
}

func codes(cs []Change) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.Code)
	}
	return out
}

// Plan 4 Task 13 Step 1: the proposal table.
func TestPropose(t *testing.T) {
	railpackNode := Detected{Builder: "railpack", Providers: []string{"node"}}
	dockerfile := Detected{Builder: "dockerfile", Providers: []string{}}
	one := []int{3000}
	two := []int{80, 443}
	none := []int{}
	tests := []struct {
		name        string
		svc         store.Service
		det         Detected
		port        *string
		wantBuilder string
		wantTarget  *int
		wantChanges []string
	}{
		{name: "react/vite → app, auto, PORT", svc: legacy(store.TypeReact), det: Detected{Builder: "railpack", Providers: []string{"node", "spa"}},
			wantBuilder: "auto", wantChanges: []string{ChangePortVariable}},
		{name: "nodejs → app, auto", svc: legacy(store.TypeNodejs), det: railpackNode,
			wantBuilder: "auto", wantChanges: []string{ChangePortVariable}},
		{name: "nextjs with its own PORT: no PORT line", svc: legacy(store.TypeNextjs), det: railpackNode, port: strp("3000"),
			wantBuilder: "auto", wantChanges: []string{}},
		{name: "nodejs whose repo has a Dockerfile loses NODE_ENV", svc: legacy(store.TypeNodejs), det: dockerfile,
			wantBuilder: "auto", wantChanges: []string{ChangePortVariable, ChangeNodeEnv}},
		{name: "docker with one EXPOSE → dockerfile + target port", svc: legacy(store.TypeDocker),
			det:         Detected{Builder: "dockerfile", LegacyImagePorts: &one},
			wantBuilder: "dockerfile", wantTarget: intp(3000), wantChanges: []string{ChangeTargetPort, ChangeNodeEnv}},
		{name: "docker with two EXPOSEs → no single port", svc: legacy(store.TypeDocker),
			det:         Detected{Builder: "dockerfile", LegacyImagePorts: &two},
			wantBuilder: "dockerfile", wantChanges: []string{ChangeNoSinglePort, ChangeNodeEnv}},
		{name: "docker without EXPOSE", svc: legacy(store.TypeDocker), det: Detected{Builder: "dockerfile", LegacyImagePorts: &none},
			wantBuilder: "dockerfile", wantChanges: []string{ChangeNoSinglePort, ChangeNodeEnv}},
		{name: "docker never deployed (ports unknown)", svc: legacy(store.TypeDocker), det: dockerfile,
			wantBuilder: "dockerfile", wantChanges: []string{ChangeNoSinglePort, ChangeNodeEnv}},
		// The docker preview always runs with builder dockerfile forced; only a
		// repo config file can make it Railpack (STAFF-1).
		{name: "docker whose railway.json selects Railpack: dockerfile saved, the file still wins", svc: legacy(store.TypeDocker),
			det: Detected{Builder: "railpack", Providers: []string{"node"}, ConfigFile: "railway.json", Effective: svcconfig.Effective{
				Settings: store.ServiceSettings{Builder: strp("railpack")}, Origin: map[string]string{"builder": "railway.json"}}},
			wantBuilder: "dockerfile", wantChanges: []string{ChangeNoSinglePort, ChangeRepoConfig}},
		{name: "docker with a saved railpack builder (ignored today) → dockerfile + builder line", svc: func() store.Service {
			s := legacy(store.TypeDocker)
			s.Settings.Builder = strp("railpack")
			return s
		}(), det: Detected{Builder: "dockerfile", LegacyImagePorts: &one, Effective: svcconfig.Effective{Origin: map[string]string{"builder": "dashboard"}}},
			wantBuilder: "dockerfile", wantTarget: intp(3000), wantChanges: []string{ChangeBuilder, ChangeTargetPort, ChangeNodeEnv}},
		{name: "docker with a saved dockerfile builder: no builder line", svc: func() store.Service {
			s := legacy(store.TypeDocker)
			s.Settings.Builder = strp("dockerfile")
			return s
		}(), det: Detected{Builder: "dockerfile", LegacyImagePorts: &one},
			wantBuilder: "dockerfile", wantTarget: intp(3000), wantChanges: []string{ChangeTargetPort, ChangeNodeEnv}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, prob := Propose(Input{Service: tc.svc, Detected: tc.det, PortVar: tc.port})
			if prob != nil {
				t.Fatalf("problem %v", prob)
			}
			if p.Settings.Builder == nil || *p.Settings.Builder != tc.wantBuilder {
				t.Fatalf("builder %v, want %s", p.Settings.Builder, tc.wantBuilder)
			}
			if !reflect.DeepEqual(p.Settings.TargetPort, tc.wantTarget) {
				t.Fatalf("targetPort %v, want %v", p.Settings.TargetPort, tc.wantTarget)
			}
			if got := codes(p.Changes); !reflect.DeepEqual(got, tc.wantChanges) {
				t.Fatalf("changes %v, want %v", got, tc.wantChanges)
			}
			for _, c := range p.Changes {
				if c.Text == "" {
					t.Fatalf("change %s has no text", c.Code)
				}
			}
		})
	}
}

// The texts are Product's (Task 12 carry-forward), word for word.
func TestProposeTexts(t *testing.T) {
	one := []int{3000}
	p, _ := Propose(Input{Service: legacy(store.TypeDocker), Detected: Detected{Builder: "dockerfile", LegacyImagePorts: &one}})
	want := []string{
		"Target port will be set to 3000, the port your image declares.",
		"NODE_ENV=production will no longer be set; add it under Variables if your app needs it.",
	}
	if got := []string{p.Changes[0].Text, p.Changes[1].Text}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
	p, _ = Propose(Input{Service: legacy(store.TypeDocker), Detected: Detected{Builder: "dockerfile"}})
	if p.Changes[0].Text != "Your image declares no single port: the app will get PORT=8080 (Infra Pilot finds another port and warns if the app ignores it)." {
		t.Fatalf("%q", p.Changes[0].Text)
	}
	sv := legacy(store.TypeDocker)
	sv.Settings.Builder = strp("railpack")
	pb, _ := Propose(Input{Service: sv, Detected: Detected{Builder: "dockerfile", LegacyImagePorts: &one}})
	if pb.Changes[0].Text != "Builder will be set to Dockerfile, which this service builds with today (the old builder ignored the saved Builder setting)." {
		t.Fatalf("%q", pb.Changes[0].Text)
	}
	p, _ = Propose(Input{Service: legacy(store.TypeNodejs), Detected: Detected{Builder: "railpack", Providers: []string{"node"}}})
	if p.Changes[0].Text != "Your app will get a PORT variable (8080) and should listen on 0.0.0.0:$PORT; Railpack's start command does this for most apps." {
		t.Fatalf("%q", p.Changes[0].Text)
	}
}

// A detect failure never reaches Propose (Run refuses a run that is not
// done); the other problems: not a legacy type, a bad PORT variable, invalid
// stored settings. None of them converts.
func TestProposeProblems(t *testing.T) {
	det := Detected{Builder: "railpack", Providers: []string{"node"}}
	for _, typ := range []string{store.TypeApp, store.TypeImage, store.TypeRedis, store.TypeMongoDB} {
		if _, p := Propose(Input{Service: legacy(typ), Detected: det}); p == nil || p.Code != CodeNotApplicable {
			t.Fatalf("%s: %v", typ, p)
		}
	}
	for _, v := range []string{"", "abc", "0", "70000", "+80", " 80", "80\n"} {
		if _, p := Propose(Input{Service: legacy(store.TypeNodejs), Detected: det, PortVar: strp(v)}); p == nil || p.Code != CodeInvalidPort {
			t.Fatalf("PORT %q: %v", v, p)
		}
	}
	bad := legacy(store.TypeNodejs)
	bad.Settings.HealthcheckPath = strp("no-slash")
	_, p := Propose(Input{Service: bad, Detected: det})
	if p == nil || p.Code != CodeInvalidSettings || p.Field != "healthcheckPath" || strings.Contains(p.Text, "no-slash") {
		t.Fatalf("%+v", p)
	}
}

// Proposed settings are normalized ("" → nil, paths cleaned) before
// Validate; the stored settings are not changed through shared pointers.
func TestProposeNormalizes(t *testing.T) {
	svc := legacy(store.TypeNodejs)
	svc.Settings.RootDirectory = strp("./apps//web/")
	svc.Settings.StartCommand = strp("   ")
	p, prob := Propose(Input{Service: svc, Detected: Detected{Builder: "railpack", Providers: []string{"node"}}})
	if prob != nil {
		t.Fatal(prob)
	}
	if p.Settings.RootDirectory == nil || *p.Settings.RootDirectory != "apps/web" || p.Settings.StartCommand != nil {
		t.Fatalf("%+v", p.Settings)
	}
	if *svc.Settings.RootDirectory != "./apps//web/" {
		t.Fatal("stored settings changed")
	}
}

// Task 5 STAFF-1: repo config notices name the file and key, show scalar
// values, never commands; a docker repo whose config selects Railpack says
// the Dockerfile is not used. Notices do not block.
func TestProposeRepoNotices(t *testing.T) {
	det := Detected{Builder: "railpack", Providers: []string{"node"}, ConfigFile: "railway.json",
		Effective: svcconfig.Effective{
			Settings: store.ServiceSettings{
				Builder: strp("railpack"), HealthcheckPath: strp("/health"), HealthcheckTimeout: intp(30),
				StartCommand: strp("node server.js --secret=\x1b[31m"), PreDeployCommand: strp("npm run migrate"),
				RestartPolicy: "always", RestartMaxRetries: intp(10),
			},
			Origin: map[string]string{"builder": "railway.json", "healthcheckPath": "railway.json", "healthcheckTimeout": "railway.json",
				"startCommand": "railway.json", "preDeployCommand": "railway.json", "restartPolicy": "railway.json",
				"restartMaxRetries": "default"},
		}}
	p, prob := Propose(Input{Service: legacy(store.TypeDocker), Detected: det})
	if prob != nil {
		t.Fatal(prob)
	}
	var texts []string
	for _, c := range p.Changes {
		if c.Code == ChangeRepoConfig {
			texts = append(texts, c.Text)
		}
	}
	want := []string{
		"railway.json sets deploy.healthcheckPath=/health: deploys now wait for it.",
		"railway.json sets deploy.healthcheckTimeout=30: the health check now waits up to 30 seconds.",
		"railway.json sets deploy.startCommand: the container now starts with that command.",
		"railway.json sets deploy.preDeployCommand: that command now runs before each deploy.",
		"railway.json sets deploy.restartPolicyType=ALWAYS: the container now restarts by that policy.",
		"railway.json selects Railpack: your Dockerfile will not be used.",
	}
	if !reflect.DeepEqual(texts, want) {
		t.Fatalf("%q", texts)
	}
	// The builder notice is for docker only (Railpack is what JS types expect),
	// and an origin that is not a known file name is ignored.
	det.Effective.Origin = map[string]string{"builder": "railway.json", "healthcheckPath": "evil\n.json"}
	p, _ = Propose(Input{Service: legacy(store.TypeNodejs), Detected: det})
	for _, c := range p.Changes {
		if c.Code == ChangeRepoConfig {
			t.Fatalf("unexpected notice %q", c.Text)
		}
	}
}
