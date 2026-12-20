import asyncio
import unittest
from contextlib import asynccontextmanager
from types import SimpleNamespace as NS
from unittest.mock import AsyncMock, patch

import runtime_host as host


class CatalogCheck(unittest.IsolatedAsyncioTestCase):
    async def test_negative_catalog_is_rechecked_before_yield(self):
        profile = host.ModelProfile("deep", "example", "medium", "")
        empty = NS(data=[])
        available = NS(data=[NS(model="example", supported_reasoning_efforts=[NS(reasoning_effort="medium")])])
        for catalogs, expected in [
            ([available], "ok"),
            ([empty, available], "ok"),
            ([empty, empty, available], "ok"),
            ([empty, empty, empty], "profile_unavailable"),
            ([NS(data=None)], "runtime_unavailable"),
        ]:
            with self.subTest(expected=expected, count=len(catalogs)):
                client = NS(metadata=None, account=AsyncMock(return_value=NS(account=True)),
                            models=AsyncMock(side_effect=catalogs))

                @asynccontextmanager
                async def factory(_):
                    yield client

                count = 0
                with patch.object(host, "runtime_version", return_value="test"), patch.object(host.asyncio,"sleep",new_callable=AsyncMock):
                    try:
                        async with host.checked_client(factory, None, profile):
                            count += 1
                    except host.HostFailure as exc:
                        self.assertEqual(exc.code, expected)
                self.assertEqual(count, int(expected == "ok"))
                self.assertEqual(client.models.await_count, len(catalogs))

    async def test_auth_failure_cancels_parallel_catalog_before_client_exit(self):
        started = asyncio.Event()
        stopped = asyncio.Event()

        async def models():
            started.set()
            try:
                await asyncio.Event().wait()
            finally:
                stopped.set()

        async def account(*, refresh_token):
            self.assertFalse(refresh_token)
            await asyncio.wait_for(started.wait(), 1)
            return NS(account=None)

        @asynccontextmanager
        async def factory(_):
            try:
                yield NS(metadata=None, account=account, models=models)
            finally:
                self.assertTrue(stopped.is_set())

        with patch.object(host, "runtime_version", return_value="test"):
            with self.assertRaises(host.HostFailure) as failure:
                async with host.checked_client(factory, None, host.ModelProfile("deep", "example", "medium", "")):
                    self.fail("unauthenticated client")
            self.assertEqual(failure.exception.code, "authentication_failed")

    async def test_preflight_failure_keeps_stage_without_private_message(self):
        for step in ("account", "catalog"):
            with self.subTest(step=step):
                client = NS(metadata=None, account=AsyncMock(return_value=NS(account=True)),
                            models=AsyncMock(return_value=NS(data=[])))
                failed = client.account if step == "account" else client.models
                failed.side_effect = RuntimeError("private message")

                @asynccontextmanager
                async def factory(_):
                    yield client

                with patch.object(host, "runtime_version", return_value="test"):
                    with self.assertRaises(host.HostFailure) as failure:
                        async with host.checked_client(factory, None, host.ModelProfile("deep", "example", "medium", "")):
                            self.fail("failed check must not activate")
                self.assertEqual(failure.exception.code, "runtime_unavailable")
                self.assertEqual(failure.exception.safe_message, f"runtime {step} check failed")
                failed.assert_awaited_once()

    async def test_no_profile_does_not_request_catalog(self):
        client = NS(metadata=None, account=AsyncMock(return_value=NS(account=True)), models=AsyncMock())

        @asynccontextmanager
        async def factory(_):
            yield client

        with patch.object(host, "runtime_version", return_value="test"):
            async with host.checked_client(factory, None, None):
                client.account.assert_awaited_once_with(refresh_token=False)
                client.models.assert_not_called()


class AssistantPreparation(unittest.TestCase):
    def test_binding_is_immutable_until_the_turn_is_supplied(self):
        frame = dict(
            protocol_version=host.PROTOCOL_VERSION, type="prepare",
            execution_id="one", kind="assistant", working_directory="/tmp",
            prompt="", sandbox="read_only", allowed_tools=[],
            model_profile=dict(profile_id="balanced", model="example",
                               effort="medium", service_tier=""),
        )
        request = host.validate_execute(frame, preparing=True)
        turn = dict(frame, type="execute", prompt="question", output_schema={"type": "object"})
        self.assertEqual(host.validate_activation(request, turn).prompt, "question")
        for change in [
            dict(execution_id="two"), dict(working_directory="/"), dict(type="prepare"),
            dict(allowed_tools=["web_search"]), dict(sandbox="workspace_write"),
            dict(model_profile=None), dict(prompt=""), dict(output_schema=[]),
        ]:
            with self.subTest(change=change), self.assertRaises(host.HostFailure):
                host.validate_activation(request, dict(turn, **change))
        for change in [dict(prompt="early"), dict(allowed_tools=["web_search"]),
                       dict(kind="episode_notes"), dict(sandbox="workspace_write"),
                       dict(model_profile=None), dict(output_schema={})]:
            with self.subTest(change=change), self.assertRaises(host.HostFailure):
                host.validate_execute(dict(frame, **change), preparing=True)
