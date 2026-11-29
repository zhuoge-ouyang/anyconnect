package diagnostics

import (
	"strings"
	"testing"
)

func TestReportRedactsFieldsAndLogBeforePreview(t *testing.T) {
	seeds := []string{"test-password-seed", "quoted password seed", "header-seed", "cookie-seed", "query-seed", "fragment-seed", "url-password-seed", "testperson@example.invalid", "private-user"}
	log := "password=test-password-seed\n--username somebody --password \"quoted password seed\"\nAuthorization: Bearer header-seed\nCookie: session=cookie-seed\nhttps://somebody:url-password-seed@example.invalid/check?opaque=query-seed#fragment-seed\nC:\\Users\\private-user\\logs\n"
	got := Build(Report{LastError: "email=testperson@example.invalid", Site: "testperson@example.invalid", Version: "1.0.13.0", Routes: 42}, log)
	for _, secret := range seeds {
		if strings.Contains(got, secret) {
			t.Errorf("preview leaked seed %q", secret)
		}
	}
	if !strings.Contains(got, "https://example.invalid/check") || !strings.Contains(got, "1.0.13.0") || !strings.Contains(got, "42") {
		t.Fatal("non-sensitive diagnostic context lost")
	}
	if redacted := Redact(log); Redact(redacted) != redacted {
		t.Fatal("log redaction must be idempotent")
	}
}

func TestRedactSensitiveFormatsAndContinuations(t *testing.T) {
	tests := []struct {
		name  string
		text  string
		seeds []string
	}{
		{"quoted JSON", `{"password": "json private seed", "status":"ready"}`, []string{"json private seed"}},
		{"escaped JSON string", `"{\"password\":\"escaped JSON seed\"}"`, []string{"escaped JSON seed"}},
		{"quoted command option", `run "--password" "command private seed"`, []string{"command private seed"}},
		{"Windows command option", `run /password:"Windows option seed"`, []string{"Windows option seed"}},
		{"short command option", `run -p "short option seed"`, []string{"short option seed"}},
		{"YAML literal block", "password: |-\n  first block seed\n  second block seed\nstatus: ready", []string{"first block seed", "second block seed"}},
		{"quoted multiline value", "password: \"first quote seed\nsecond quote seed\"\nstatus: ready", []string{"first quote seed", "second quote seed"}},
		{"folded authorization header", "Authorization: Bearer\n\theader continuation seed\n another header seed\nstatus: ready", []string{"header continuation seed", "another header seed"}},
		{"folded cookie header", "Set-Cookie: session=first cookie seed\n\tsecond cookie seed\nstatus: ready", []string{"first cookie seed", "second cookie seed"}},
		{"JSON value on next line", "\"token\":\n\"unindented token seed\"\nstatus: ready", []string{"unindented token seed"}},
		{"JSON secret array", "\"credentials\": [\n\"first array seed\",\n\"second array seed\"\n]\nstatus: ready", []string{"first array seed", "second array seed"}},
		{"JSON secret object on next line", "\"credentials\":\n{\n\"arbitrary\":\"object seed\"\n}\nstatus: ready", []string{"object seed"}},
		{"Chinese field", "密码：unicode private seed\nstatus: ready", []string{"unicode private seed"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Redact(tt.text)
			for _, seed := range tt.seeds {
				if strings.Contains(got, seed) {
					t.Fatalf("redaction leaked %q: %s", seed, got)
				}
			}
			if Redact(got) != got {
				t.Fatalf("redaction not idempotent: %q -> %q", got, Redact(got))
			}
		})
	}
}

func TestRedactURLIdentifiersAndIPAddresses(t *testing.T) {
	text := "https://url-user:url-private-seed@example.invalid/check?opaque=query-private-seed#fragment-private-seed\n" +
		`HTTPS:\/\/url-user:url-private-seed@example.invalid/check?opaque=query-private-seed#fragment-private-seed` + "\n" +
		"https://192.0.2.61:443/check https://[2001:db8::61]/check\n" +
		"https://example.invalid/home/path-user/check\n" +
		"mail-person@example.invalid\n" +
		`C:\Users\profile user\logs` + "\n" +
		`C:\\Users\\escaped-user\\logs` + "\n" +
		`C:\Users\O'private-user\logs` + "\n" +
		"/home/linux-user/logs /Users/mac-user/logs\n" +
		"network 192.0.2.62/24 [2001:db8::62]:443 fe80::62%Ethernet ::ffff:192.0.2.63\n"
	got := Redact(text)
	for _, seed := range []string{
		"url-user", "url-private-seed", "query-private-seed", "fragment-private-seed",
		"192.0.2.61", "2001:db8::61", "path-user", "mail-person@example.invalid",
		"profile user", "escaped-user", "O'private-user", "linux-user", "mac-user", "192.0.2.62",
		"2001:db8::62", "fe80::62%Ethernet", "::ffff:192.0.2.63",
	} {
		if strings.Contains(got, seed) {
			t.Errorf("redaction leaked %q: %s", seed, got)
		}
	}
	if !strings.Contains(got, "https://example.invalid/check") || !strings.Contains(got, "redacted-ip.invalid:443/check") {
		t.Fatalf("URL diagnostic context lost: %s", got)
	}
	if Redact(got) != got {
		t.Fatalf("identifier redaction not idempotent: %q -> %q", got, Redact(got))
	}
}

func TestBuildPreservesTrustedVersionAndExplainsPreviewBoundary(t *testing.T) {
	got := Build(Report{Version: "1.0.13.0", Health: "address=192.0.2.71", LastError: "peer=[2001:db8::71]"}, "unmarked free text seed\nIP=192.0.2.72")
	for _, seed := range []string{"192.0.2.71", "2001:db8::71", "192.0.2.72"} {
		if strings.Contains(got, seed) {
			t.Errorf("report leaked address %q", seed)
		}
	}
	for _, want := range []string{"版本：1.0.13.0", "unmarked free text seed", "无法识别所有自由文本", "请检查预览", "未上传任何数据"} {
		if !strings.Contains(got, want) {
			t.Errorf("report missing %q", want)
		}
	}
	if got := Build(Report{Version: "1.0.13.0\nversion-injection-seed"}, ""); strings.Contains(got, "version-injection-seed") {
		t.Fatalf("unvalidated version field bypassed redaction: %s", got)
	}
}
