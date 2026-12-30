import io
import json
import unittest
from contextlib import redirect_stderr
from unittest.mock import patch
from urllib.error import HTTPError, URLError

from scripts import telegram_chats as telegram


class TelegramSetupTest(unittest.TestCase):
    token = "123456:fake_TEST-KEY"

    def setUp(self):
        self.log = io.StringIO()
        context = redirect_stderr(self.log)
        context.__enter__()
        self.addCleanup(context.__exit__, None, None, None)
        opener = patch("urllib.request.build_opener")
        self.http = opener.start().return_value.open
        self.addCleanup(opener.stop)

    def run_dialog(self, answers, responses):
        self.http.side_effect = [
            reply if isinstance(reply, Exception) else
            io.BytesIO(json.dumps({"ok": True, "result": reply}).encode())
            for reply in responses
        ]
        with patch("getpass.getpass", side_effect=answers):
            return telegram.choose(self.token)

    def tearDown(self):
        self.assertNotIn(self.token, self.log.getvalue())
        self.assertNotIn("-100101010", self.log.getvalue())

    def test_retry_after_empty_then_choose_group(self):
        group = {"id": -100101010, "title": "Designa\x1b\n"}
        events = [
            {"message": {"chat": {"first_name": "Persona", "id": 99}}},
            {"message": {"chat": group, "from": {"id": 99}}},
            {"message": {"chat": group}},
        ]
        result = self.run_dialog(
            ["", "", "3", "2,2"],
            [{"username": "DemoBot"}, {}, [], {}, events, group],
        )
        self.assertEqual(result, "-100101010")
        self.assertIn("/start@DemoBot", self.log.getvalue())
        self.assertIn("Sin chats pendientes", self.log.getvalue())
        self.assertIn("2. Designa\n", self.log.getvalue())
        self.assertIn("Selección inválida", self.log.getvalue())
        self.assertNotIn("\x1b", self.log.getvalue())
        requests = [call.args[0] for call in self.http.call_args_list]
        self.assertEqual(json.loads(requests[2].data), {"timeout": 0})
        self.assertEqual(json.loads(requests[-1].data), {"chat_id": "-100101010"})

    def test_webhook_preserved_and_duplicate_recipients_resolved(self):
        group = {"id": -100101010}
        result = self.run_dialog(
            ["", "@canal, -100101010,99"],
            [{"username": "DemoBot"}, {"url": "https://private.invalid/"}, group, group, {"id": 99}],
        )
        self.assertEqual(result, "-100101010,99")
        self.assertNotIn("private.invalid", self.log.getvalue())
        self.assertEqual([c.args[0].full_url.split("/")[-1] for c in self.http.call_args_list],
                         ["getMe", "getWebhookInfo", "getChat", "getChat", "getChat"])

    def test_bot_removed_from_group(self):
        group = {"id": -17, "title": "Anterior"}
        self.assertEqual(telegram.recent_chats([
            {"message": {"chat": group}},
            {"my_chat_member": {"chat": group, "new_chat_member": {"status": "kicked"}}},
        ]), {})

    def test_polling_conflict_and_inaccessible_chat_allow_manual_retry(self):
        self.assertEqual(self.run_dialog(
            ["", "nombre inválido", "-100101010", "99"],
            [{"username": "DemoBot"}, {}, HTTPError(self.token, 409, self.token, {}, None),
             HTTPError(self.token, 403, self.token, {}, None), {"id": 99}],
        ), "99")
        self.assertIn("Otro servicio", self.log.getvalue())
        self.assertIn("acceso del bot", self.log.getvalue())

    def test_failures_hide_credentials(self):
        for error, message in [(HTTPError(self.token, 401, self.token, {}, None), "rechazó"),
                               (URLError(self.token), "conectar")]:
            with self.assertRaisesRegex(telegram.SetupError, message) as failure:
                self.run_dialog([], [error])
            self.assertNotIn(self.token, str(failure.exception))
