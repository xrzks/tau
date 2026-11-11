package tool

import (
	"context"
	"slices"
	"testing"
)

func TestChildEnvDropsCredentials(t *testing.T) {
	t.Setenv(keepEnvVar, "GH_TOKEN")
	got := childEnv([]string{
		"PATH=/bin",
		"DEEPSEEK_API_KEY=sk-1",
		"GITHUB_TOKEN=gh-1",
		"GH_TOKEN=gh-2",
		"AWS_SECRET_ACCESS_KEY=aws",
		"token=lower",
		"PASSWORD=pw",
		"SSH_AUTH_SOCK=/tmp/agent",
		"TOKENIZERS_PARALLELISM=false",
	})
	want := []string{"PATH=/bin", "GH_TOKEN=gh-2", "SSH_AUTH_SOCK=/tmp/agent", "TOKENIZERS_PARALLELISM=false"}
	if !slices.Equal(got, want) {
		t.Fatalf("childEnv = %q, want %q", got, want)
	}
}

func TestBashCannotReadTheAPIKey(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "sk-secret")
	t.Setenv(keepEnvVar, "")
	res, err := Bash{}.Run(context.Background(), []byte(`{"command":"echo ${DEEPSEEK_API_KEY-unset}"}`))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Text != "unset\n" {
		t.Fatalf("output = %q, want the key withheld", res.Text)
	}
}

func TestBashKeepsNamedCredentials(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "sk-secret")
	t.Setenv(keepEnvVar, "DEEPSEEK_API_KEY")
	res, err := Bash{}.Run(context.Background(), []byte(`{"command":"echo $DEEPSEEK_API_KEY"}`))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Text != "sk-secret\n" {
		t.Fatalf("output = %q, want the named key passed through", res.Text)
	}
}
