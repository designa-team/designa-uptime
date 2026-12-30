#!/usr/bin/env bash
# Run in pilot mode before enabling Telegram. Values travel only over stdin.
set +x
set -euo pipefail
region=${AWS_REGION:-mx-central-1}
prefix=/designa-uptime/NOTIFICATION_TELEGRAM
command -v aws >/dev/null || { echo 'Se requiere AWS CLI.' >&2; exit 1; }

put() {
  if ! printf '%s' "$2" | aws --region "$region" ssm put-parameter \
      --name "$1" --type SecureString --tier Standard --overwrite \
      --value file:///dev/stdin --no-cli-pager >/dev/null 2>&1; then
    echo "No se pudo guardar $1 en $region. Revisa el perfil AWS y sus permisos. Puedes reintentar la configuración." >&2
    exit 1
  fi
}

# Clear inherited export attributes before putting secrets in shell variables.
unset token chats
trap 'unset token chats' EXIT
read -rs -p 'Token del bot de Telegram de @BotFather (oculto): ' token
printf '\n' >&2
token_pattern='^[0-9]+:[A-Za-z0-9_-]+$'
if ! [[ $token =~ $token_pattern ]]; then
  echo 'Formato de token inválido. Copia el token completo de @BotFather, incluidos los dígitos y los dos puntos. No se modificó SSM.' >&2
  exit 1
fi

if [[ -t 0 ]]; then
  command -v python3 >/dev/null || { echo 'Se requiere Python 3 para buscar chats.' >&2; exit 1; }
  # The helper reads the token from stdin and prompts on the controlling terminal.
  chats=$(printf '%s' "$token" | python3 -B "$(dirname "$0")/telegram_chats.py")
else
  # Preserve the two-line input format for non-interactive use.
  read -rs chats || [[ -n $chats ]]
fi
chat_pattern='^[[:space:]]*(-?[1-9][0-9]*|@[A-Za-z0-9_]+)[[:space:]]*(,[[:space:]]*(-?[1-9][0-9]*|@[A-Za-z0-9_]+)[[:space:]]*)*$'
if ! [[ $chats =~ $chat_pattern ]]; then
  echo 'Chats inválidos. Usa ID numéricos con su signo o @canal, separados por comas. No se modificó SSM.' >&2
  exit 1
fi

put "${prefix}_BOT_KEY" "$token"
put "${prefix}_CHAT_ID" "$chats"
put "$prefix" true
echo "Configuración de Telegram guardada en SSM ($region)."
