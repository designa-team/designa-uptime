package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
)

const (
	testToken = "123456:fake_TEST-KEY"
	testChat  = "-100101010"
)

type fakeParameters map[string]string

func (p fakeParameters) GetParameters(ctx context.Context, in *ssm.GetParametersInput, _ ...func(*ssm.Options)) (*ssm.GetParametersOutput, error) {
	if _, ok := ctx.Deadline(); !ok || !aws.ToBool(in.WithDecryption) || !slices.Equal(in.Names, []string{enabledParameter, tokenParameter, chatsParameter}) {
		return nil, errors.New("unexpected request")
	}
	if p == nil {
		return nil, errors.New("private detail: " + testToken)
	}
	var out ssm.GetParametersOutput
	for name, value := range p {
		out.Parameters = append(out.Parameters, types.Parameter{Name: aws.String(name), Value: aws.String(value), Type: types.ParameterTypeSecureString})
	}
	return &out, nil
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestTelegramChats(t *testing.T) {
	sender := New(nil)
	for _, flag := range []string{"true", "1"} {
		sender.ssm = fakeParameters{enabledParameter: flag, tokenParameter: testToken, chatsParameter: testChat + ", @Alerts, @alerts, 123 , " + testChat}
		ids, err := sender.Chats(t.Context())
		if err != nil || !slices.Equal(ids, []string{testChat, "@Alerts", "123"}) {
			t.Fatalf("chats: %v, %v", ids, err)
		}
	}
	for _, input := range []fakeParameters{
		nil, {}, {enabledParameter: "bad"}, {enabledParameter: "true"},
		{enabledParameter: "true", tokenParameter: testToken},
		{enabledParameter: "1", tokenParameter: testToken, chatsParameter: testChat + ","},
		{enabledParameter: "1", tokenParameter: testToken + "/bad", chatsParameter: testChat},
	} {
		sender.ssm = input
		ids, err := sender.Chats(t.Context())
		if err == nil || len(ids) > 0 || sender.token != "" || strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), testChat) {
			t.Fatalf("invalid configuration not rejected safely: %v", err)
		}
	}
	for _, flag := range []string{"false", "0"} {
		sender.ssm = fakeParameters{enabledParameter: flag}
		if ids, err := sender.Chats(t.Context()); len(ids) > 0 || err != nil {
			t.Fatal("explicit disable", ids, err)
		}
	}
}

func TestTelegramSend(t *testing.T) {
	const text = "🔴 Servicio <privado>\nNo responde"
	sender := New(nil)
	sender.ssm = fakeParameters{enabledParameter: "true", tokenParameter: testToken, chatsParameter: testChat}
	if _, err := sender.Chats(t.Context()); err != nil {
		t.Fatal(err)
	}
	sent := 0
	sender.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		sent++
		if _, ok := r.Context().Deadline(); !ok || r.Method != "POST" || r.URL.String() != "https://api.telegram.org/bot"+testToken+"/sendMessage" || r.Header.Get("Content-Type") != "application/json" {
			t.Fatal("invalid request")
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload["chat_id"] != testChat || payload["text"] != text || payload["parse_mode"] != nil {
			t.Fatalf("invalid plain text payload: %+v", payload)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})
	if err := sender.Send(t.Context(), testChat, text); err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(t.Context(), "999", text); err == nil {
		t.Fatal("unexpected recipient")
	}
	if err := sender.Send(t.Context(), testChat, strings.Repeat("á", 4097)); err == nil {
		t.Fatal("accepted long message")
	}
	if sent != 1 {
		t.Fatalf("wanted one message, sent %d", sent)
	}
}

func TestTelegramFailurePrivacy(t *testing.T) {
	sender := New(nil)
	sender.token = testToken
	sender.chats = []string{testChat}
	for _, status := range []int{0, 200, 307, 429, 503} {
		calls := 0
		sender.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			calls++
			if status == 0 {
				return nil, errors.New("connection failed to " + r.URL.String())
			}
			body := `{"ok":false,"description":"` + testToken + " " + testChat + `"}`
			return &http.Response{StatusCode: status, Header: http.Header{"Location": {"https://example.org/"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		err := sender.Send(t.Context(), testChat, "texto privado")
		if calls != 1 || err == nil || strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), testChat) {
			t.Fatalf("unsafe error handling on %d: %v, calls=%d", status, err, calls)
		}
	}
}

func TestConfigureTelegram(t *testing.T) {
	// Only a fake aws executable is on PATH, with no network calls.
	dir := t.TempDir()
	fake := `#!/bin/bash
echo "$*" >> "$LOG"
read -r value || true
case "$6" in
  */NOTIFICATION_TELEGRAM_BOT_KEY) [[ "$value" == "123456:fake_TEST-KEY" ]] ;;
  */NOTIFICATION_TELEGRAM_CHAT_ID) [[ "$value" == "-100101010" ]] ;;
  */NOTIFICATION_TELEGRAM) [[ "$value" == "true" ]] ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	logfile := filepath.Join(dir, "calls")
	run := func(input string) error {
		cmd := exec.CommandContext(t.Context(), "/bin/bash", "../../scripts/configure-telegram.sh")
		cmd.Env = []string{"PATH=" + dir, "LOG=" + logfile}
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if strings.Contains(string(out), testToken) || strings.Contains(string(out), testChat) {
			t.Fatal("credentials printed")
		}
		return err
	}
	if err := run(testToken + "\ninvalid chat\n"); err == nil {
		t.Fatal("invalid chat accepted")
	}
	if err := run(testToken + "\n" + testChat + "\n"); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(logfile)
	if err != nil {
		t.Fatal(err)
	}
	str := string(args)
	if strings.Count(str, "--type SecureString") != 3 || strings.Count(str, "--value file:///dev/stdin") != 3 || strings.Contains(str, testToken) || strings.Contains(str, testChat) {
		t.Fatal("unexpected parameters or credentials in argv")
	}
}
