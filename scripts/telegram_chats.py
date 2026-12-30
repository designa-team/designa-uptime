"""Interactive chat selection for configure-telegram.sh. Only IDs go to stdout."""
import getpass
import http.client
import json
import re
import sys
import urllib.error
import urllib.request
import warnings


class SetupError(Exception):
    """Safe to display. HTTP exceptions can contain the full token."""


class RetryChat(SetupError):
    """The operator can retry without re-entering the token."""


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def request(token, method, **params):
    req = urllib.request.Request(
        f"https://api.telegram.org/bot{token}/{method}",
        data=json.dumps(params).encode(), headers={"Content-Type": "application/json"},
    )
    try:
        with urllib.request.build_opener(NoRedirect).open(req, timeout=10) as response:
            data = json.load(response)
        if data.get("ok") and "result" in data:
            return data["result"]
        code = data.get("error_code")
    except urllib.error.HTTPError as exc:
        code = exc.code
    except (OSError, ValueError, http.client.HTTPException):
        raise SetupError("No se pudo conectar con Telegram. Revisa tu conexión e inténtalo de nuevo.") from None

    if code == 401 or (method == "getMe" and code in (400, 404)):
        raise SetupError("Telegram rechazó el token. Revisa /mybots → API Token en @BotFather.")
    if code == 429:
        raise SetupError("Telegram limitó las consultas. Espera un momento y vuelve a intentarlo.")
    if method == "getUpdates" and code == 409:
        raise RetryChat("Otro servicio está leyendo eventos o hay un webhook activo. Introduce el ID manualmente.")
    if method == "getChat" and code in (400, 403):
        raise RetryChat("El bot no pudo consultar uno de los chats. Revisa el ID y el acceso del bot.")
    raise SetupError("Telegram no pudo atender la consulta. Inténtalo más tarde.")


def tell(message):
    print(message, file=sys.stderr)


def ask(prompt):
    # getpass uses /dev/tty even when stdin contains the token.
    with warnings.catch_warnings():
        warnings.simplefilter("error", getpass.GetPassWarning)
        return getpass.getpass(prompt).strip()


def recent_chats(updates):
    chats = {}
    for update in updates:
        for kind in ("message", "channel_post", "my_chat_member", "edited_message", "edited_channel_post"):
            event = update.get(kind, {})
            chat = event.get("chat", {})
            chat_id = str(chat.get("id"))
            if not re.fullmatch(r"-?[1-9][0-9]*", chat_id):
                continue
            if event.get("new_chat_member", {}).get("status") in ("left", "kicked"):
                chats.pop(chat_id, None)
                continue
            title = chat.get("title") or chat.get("first_name") or "Chat"
            if chat.get("username"):
                title += " @" + chat["username"]
            # Chat names are untrusted terminal input.
            chats[chat_id] = "".join(c for c in title if c.isprintable())[:100]
    return chats


def discover(token, username):
    if request(token, "getWebhookInfo").get("url"):
        raise RetryChat("El bot tiene un webhook activo. Se conservó intacto. Introduce el ID manual o cancela con Ctrl+C.")
    # Omitting offset and allowed_updates preserves pending events and filters.
    chats = recent_chats(request(token, "getUpdates", timeout=0))
    if not chats:
        tell(f"Sin chats pendientes. Envía /start@{username} en el grupo o /start en privado y vuelve a buscar.")
        raise RetryChat("Si otro servicio lee los mensajes, puedes introducir el ID manualmente.")
    options = {}
    for number, (chat_id, title) in enumerate(chats.items(), 1):
        tell(f"  {number}. {title}")
        options[str(number)] = chat_id
    while True:
        answer = ask("Elige por número de lista (ej. 1,2) o pulsa Enter para volver (entrada oculta): ")
        if not answer:
            return []
        selected = [item.strip() for item in answer.split(",")]
        if all(item in options for item in selected):
            return [options[item] for item in selected]
        tell("Selección inválida. Elige los números de la lista.")


def choose(token):
    username = request(token, "getMe")["username"]
    tell(f"Bot verificado · @{username}")
    tell(f"Para un grupo, agrega al bot y envía /start@{username} en ese grupo.")
    tell(f"Para un chat privado, abre @{username} y envía /start.")
    while True:
        raw = ask("Pulsa Enter para buscar chats o pega los ID separados por comas (ocultos): ")
        try:
            ids = [part.strip() for part in raw.split(",")] if raw else discover(token, username)
            if not ids:
                continue
            if not all(re.fullmatch(r"-?[1-9][0-9]*|@[A-Za-z0-9_]+", item) for item in ids):
                raise RetryChat("Usa el ID numérico con su signo o @canal. Para buscar por nombre, pulsa Enter.")
            resolved = [str(request(token, "getChat", chat_id=item)["id"]) for item in dict.fromkeys(ids)]
            return ",".join(dict.fromkeys(resolved))
        except RetryChat as exc:
            tell(exc)


if __name__ == "__main__":
    if sys.stdin.isatty() or sys.stdout.isatty():
        sys.exit("Ejecuta ./scripts/configure-telegram.sh desde la terminal.")
    try:
        print(choose(sys.stdin.read()))
    except SetupError as exc:
        sys.exit(f"{exc} No se modificó SSM.")
    except (KeyboardInterrupt, EOFError, getpass.GetPassWarning):
        sys.exit("Configuración cancelada. No se modificó SSM.")
