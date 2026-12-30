// Package alerts delivers private notifications without exposing Telegram
// credentials, chat identifiers or notification bodies via errors.
package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

const (
	enabledParameter = "/designa-uptime/NOTIFICATION_TELEGRAM"
	tokenParameter   = enabledParameter + "_BOT_KEY"
	chatsParameter   = enabledParameter + "_CHAT_ID"
)

var (
	tokenPattern = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)
	chatPattern  = regexp.MustCompile(`^(-?[1-9][0-9]*|@[A-Za-z0-9_]+)$`)
)

type parameters interface {
	GetParameters(context.Context, *ssm.GetParametersInput, ...func(*ssm.Options)) (*ssm.GetParametersOutput, error)
}

// Telegram is scoped to one invocation. Load the current recipients with
// Chats before calling Send, so a rotation takes effect on the next run.
type Telegram struct {
	ssm   parameters
	http  *http.Client
	token string
	chats []string
}

func New(client *ssm.Client) *Telegram {
	return &Telegram{
		ssm: client,
		http: &http.Client{
			Timeout:       6 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (t *Telegram) Chats(ctx context.Context) ([]string, error) {
	t.token, t.chats = "", nil
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	out, err := t.ssm.GetParameters(ctx, &ssm.GetParametersInput{
		Names:          []string{enabledParameter, tokenParameter, chatsParameter},
		WithDecryption: aws.Bool(true),
	})
	if err != nil {
		return nil, errors.New("no se pudo leer la configuración de Telegram en SSM")
	}
	params := map[string]string{}
	for _, p := range out.Parameters {
		params[aws.ToString(p.Name)] = strings.TrimSpace(aws.ToString(p.Value))
	}
	switch strings.ToLower(params[enabledParameter]) {
	case "false", "0":
		return nil, nil
	case "true", "1":
	default:
		return nil, errors.New("NOTIFICATION_TELEGRAM debe ser true o false")
	}
	if !tokenPattern.MatchString(params[tokenParameter]) {
		return nil, errors.New("falta el token de Telegram o su formato es inválido")
	}
	var chats []string
	seen := map[string]bool{}
	for _, raw := range strings.Split(params[chatsParameter], ",") {
		id := strings.TrimSpace(raw)
		if !chatPattern.MatchString(id) {
			return nil, errors.New("falta un identificador de chat de Telegram o su formato es inválido")
		}
		key := strings.ToLower(id)
		if !seen[key] {
			chats = append(chats, id)
			seen[key] = true
		}
	}
	t.token, t.chats = params[tokenParameter], chats
	return slices.Clone(chats), nil
}

func (t *Telegram) Send(ctx context.Context, chatID, text string) error {
	if t.token == "" || !slices.Contains(t.chats, chatID) {
		return errors.New("destinatario de Telegram no configurado")
	}
	if strings.TrimSpace(text) == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 4096 {
		return errors.New("el mensaje de Telegram debe contener de 1 a 4096 caracteres")
	}
	body, err := json.Marshal(map[string]any{
		"chat_id": chatID, "text": text,
		"link_preview_options": map[string]bool{"is_disabled": true},
	})
	if err != nil {
		return errors.New("no se pudo preparar el mensaje de Telegram")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+t.token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return errors.New("no se pudo preparar la solicitud de Telegram")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := t.http.Do(req)
	if err != nil {
		// http.Client errors include the entire URL, including the bot token.
		return errors.New("no se pudo contactar con Telegram")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Telegram respondió con HTTP %d", res.StatusCode)
	}
	var result struct {
		OK bool `json:"ok"`
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&result); err != nil || !result.OK {
		return errors.New("Telegram no confirmó la entrega del mensaje")
	}
	return nil
}
