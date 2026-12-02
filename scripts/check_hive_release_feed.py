#!/usr/bin/env python3
"""Verify that the public QSDM Hive updater feed matches an approved release."""

from __future__ import annotations

import argparse
import base64
import hashlib
import json
import os
import re
import shutil
import ssl
import subprocess
import sys
import urllib.error
import urllib.request
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path


# Hive 1.4.21+ trusts only the v2 release key and reads the self-contained
# hive-v2 channel. The v1 files directly under /downloads serve Hive <= 1.4.20.
DEFAULT_BASE_URL = "https://qsdm.tech/downloads/hive-v2"
PINNED_RELEASE_KEY_ID = (
    "4081bf2c4755f4c5c1565b4fac75e14a7e0b52042ac3d34bf8a7f525866c64a9"
)
RELEASE_ENVELOPE_SUFFIX = "-v2"
SEMVER_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+$")
COMMIT_RE = re.compile(r"^[0-9a-f]{40}$")
# An ML-DSA-87 signature is 4,627 bytes; the envelope carries it as lowercase hex,
# the same encoding Hive requires (qsdmReleaseManifest.ts).
SIGNATURE_RE = re.compile(r"^[0-9a-f]{9254}$")
# The public trust root Hive pins at build time.
TRUST_KEY_PATH = (
    Path(__file__).resolve().parent.parent
    / "QSDM" / "deploy" / "release-trust" / "qsdm-hive-release-key-v2.json"
)
# The qsdmcli binary that verifies the ML-DSA-87 signature (`qsdmcli wallet verify`,
# the verifier Hive bundles). Defaults to `qsdmcli` on PATH.
VERIFIER_ENV = "QSDM_RELEASE_VERIFIER"

SignatureVerifier = Callable[[bytes, str, str], None]


class FeedCheckError(RuntimeError):
    """Raised when the public release feed is missing or inconsistent."""


@dataclass(frozen=True)
class UpdaterManifest:
    version: str
    path: str


def parse_updater_manifest(content: str, source: str) -> UpdaterManifest:
    values: dict[str, str] = {}
    for line in content.splitlines():
        match = re.match(r"^(version|path):\s*['\"]?([^'\"\s]+)", line.strip())
        if match and match.group(1) not in values:
            values[match.group(1)] = match.group(2)

    if not values.get("version") or not values.get("path"):
        raise FeedCheckError(f"{source} is missing version or path")
    return UpdaterManifest(version=values["version"], path=values["path"])


def load_pinned_public_key(path: Path = TRUST_KEY_PATH) -> str:
    """The pinned release public key, checked against PINNED_RELEASE_KEY_ID."""
    try:
        key = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError) as error:
        raise FeedCheckError(f"cannot read the pinned release key {path}: {error}") from error
    public_key = key.get("public_key")
    if (
        key.get("schema") != "qsdm.release-trust-key.v1"
        or key.get("algorithm") != "ML-DSA-87"
        or key.get("key_id") != PINNED_RELEASE_KEY_ID
        or not isinstance(public_key, str)
        or not re.fullmatch(r"[0-9a-f]{5184}", public_key)
    ):
        raise FeedCheckError(f"pinned release key {path} is invalid")
    if hashlib.sha256(bytes.fromhex(public_key)).hexdigest() != PINNED_RELEASE_KEY_ID:
        raise FeedCheckError(f"pinned release key {path} does not match its key_id")
    return public_key


def verify_signature_with_qsdmcli(manifest: bytes, signature_hex: str, source: str) -> None:
    """Verify the ML-DSA-87 signature over the exact manifest bytes, as Hive does."""
    verifier = os.environ.get(VERIFIER_ENV, "").strip() or shutil.which("qsdmcli")
    if not verifier:
        raise FeedCheckError(
            f"cannot verify {source}: no qsdmcli found (set {VERIFIER_ENV})"
        )
    public_key = load_pinned_public_key()
    try:
        result = subprocess.run(
            [
                verifier, "wallet", "verify",
                "--public-key", public_key,
                "--message-file", "-",
                "--signature", signature_hex,
            ],
            input=manifest,
            capture_output=True,
            timeout=30,
            check=False,
        )
    except (OSError, subprocess.SubprocessError) as error:
        raise FeedCheckError(f"cannot run the release verifier for {source}: {error}") from error
    if result.returncode != 0:
        detail = result.stderr.decode("utf-8", "replace").strip()
        raise FeedCheckError(f"{source} signature does not verify: {detail}")


def validate_release_envelope(
    content: str,
    *,
    source: str,
    expected_version: str,
    expected_commit: str,
    expected_platform: str,
    expected_artifact: str,
    verify_signature: SignatureVerifier | None = None,
) -> None:
    try:
        envelope = json.loads(content)
    except json.JSONDecodeError as error:
        raise FeedCheckError(f"{source} is not valid JSON: {error}") from error

    if envelope.get("schema") != "qsdm.signed-release.v1":
        raise FeedCheckError(f"{source} has an unsupported envelope schema")
    if envelope.get("algorithm") != "ML-DSA-87":
        raise FeedCheckError(f"{source} is not signed with ML-DSA-87")
    if envelope.get("key_id") != PINNED_RELEASE_KEY_ID:
        raise FeedCheckError(f"{source} is signed by an unapproved release key")

    signature = envelope.get("signature")
    if not isinstance(signature, str) or not SIGNATURE_RE.fullmatch(signature):
        raise FeedCheckError(f"{source} has no valid ML-DSA-87 signature")

    encoded_manifest = envelope.get("manifest_base64")
    if not isinstance(encoded_manifest, str) or not encoded_manifest:
        raise FeedCheckError(f"{source} has no signed manifest payload")
    try:
        manifest_bytes = base64.b64decode(encoded_manifest, validate=True)
    except ValueError as error:
        raise FeedCheckError(f"{source} has an invalid signed manifest: {error}") from error
    # The signature covers the exact manifest bytes; check it before trusting
    # anything inside them.
    (verify_signature or verify_signature_with_qsdmcli)(manifest_bytes, signature, source)
    try:
        manifest = json.loads(manifest_bytes.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as error:
        raise FeedCheckError(f"{source} has an invalid signed manifest: {error}") from error

    expected_fields = {
        "schema": "qsdm.release-manifest.v1",
        "product": "qsdm-hive",
        "channel": "stable",
        "version": expected_version,
        "commit": expected_commit,
        "platform": expected_platform,
        "key_id": PINNED_RELEASE_KEY_ID,
    }
    for field, expected in expected_fields.items():
        if manifest.get(field) != expected:
            raise FeedCheckError(
                f"{source} signed manifest {field} is {manifest.get(field)!r}; "
                f"expected {expected!r}"
            )

    artifacts = manifest.get("artifacts")
    if not isinstance(artifacts, list):
        raise FeedCheckError(f"{source} signed manifest has no artifact list")
    if not any(
        isinstance(artifact, dict)
        and artifact.get("name") == expected_artifact
        and artifact.get("role") == "installer"
        for artifact in artifacts
    ):
        raise FeedCheckError(
            f"{source} does not authorize installer {expected_artifact}"
        )


def verify_feed(
    *,
    base_url: str,
    expected_version: str,
    expected_commit: str,
    fetch_text: Callable[[str], str],
    require_url: Callable[[str], None],
    verify_signature: SignatureVerifier | None = None,
) -> None:
    base_url = base_url.rstrip("/")
    expected_artifacts = {
        "windows": f"qsdm-hive-{expected_version}-win-x64.exe",
        "linux": f"qsdm-hive-{expected_version}-linux-x86_64.AppImage",
    }
    manifest_names = {"windows": "latest.yml", "linux": "latest-linux.yml"}

    for platform in ("windows", "linux"):
        manifest_name = manifest_names[platform]
        manifest_url = f"{base_url}/{manifest_name}"
        updater_manifest = parse_updater_manifest(
            fetch_text(manifest_url), manifest_url
        )
        if updater_manifest.version != expected_version:
            raise FeedCheckError(
                f"{manifest_url} advertises {updater_manifest.version}; "
                f"expected {expected_version}"
            )
        expected_artifact = expected_artifacts[platform]
        if updater_manifest.path != expected_artifact:
            raise FeedCheckError(
                f"{manifest_url} points to {updater_manifest.path}; "
                f"expected {expected_artifact}"
            )
        require_url(f"{base_url}/{expected_artifact}")

        envelope_url = (
            f"{base_url}/qsdm-hive-release-{platform}{RELEASE_ENVELOPE_SUFFIX}.json"
        )
        validate_release_envelope(
            fetch_text(envelope_url),
            source=envelope_url,
            expected_version=expected_version,
            expected_commit=expected_commit,
            expected_platform=platform,
            expected_artifact=expected_artifact,
            verify_signature=verify_signature,
        )


def _fetch_text(url: str) -> str:
    request = urllib.request.Request(
        url, headers={"User-Agent": "qsdm-hive-release-feed-check/1"}
    )
    try:
        with urllib.request.urlopen(
            request, timeout=20, context=_certificate_context()
        ) as response:
            return response.read().decode("utf-8")
    except (urllib.error.URLError, TimeoutError, UnicodeDecodeError) as error:
        raise FeedCheckError(f"could not read {url}: {error}") from error


def _require_url(url: str) -> None:
    request = urllib.request.Request(
        url,
        method="HEAD",
        headers={"User-Agent": "qsdm-hive-release-feed-check/1"},
    )
    try:
        with urllib.request.urlopen(
            request, timeout=20, context=_certificate_context()
        ) as response:
            if response.status != 200:
                raise FeedCheckError(f"{url} returned HTTP {response.status}")
    except (urllib.error.URLError, TimeoutError) as error:
        raise FeedCheckError(f"could not reach {url}: {error}") from error


def _certificate_context() -> ssl.SSLContext:
    # Some supported Windows operator hosts use Python builds whose bundled
    # OpenSSL trust path is stale even though the Windows and Git trust stores
    # are current. Prefer certifi when the host already provides it; CI needs no
    # additional dependency and continues to use its operating-system bundle.
    try:
        import certifi
    except ImportError:
        return ssl.create_default_context()
    return ssl.create_default_context(cafile=certifi.where())


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--expected-version", required=True)
    parser.add_argument("--expected-commit", required=True)
    parser.add_argument("--base-url", default=DEFAULT_BASE_URL)
    args = parser.parse_args()

    if not SEMVER_RE.fullmatch(args.expected_version):
        parser.error("--expected-version must be MAJOR.MINOR.PATCH")
    if not COMMIT_RE.fullmatch(args.expected_commit):
        parser.error("--expected-commit must be a full lowercase Git commit")

    try:
        verify_feed(
            base_url=args.base_url,
            expected_version=args.expected_version,
            expected_commit=args.expected_commit,
            fetch_text=_fetch_text,
            require_url=_require_url,
        )
    except FeedCheckError as error:
        print(f"QSDM Hive production feed check failed: {error}", file=sys.stderr)
        print(
            "Publish the locally signed Windows and Linux release with "
            "QSDM/deploy/scripts/publish_hive_dual_platform_release.sh, "
            "then rerun the release workflow.",
            file=sys.stderr,
        )
        return 1

    print(
        f"QSDM Hive production feed matches {args.expected_version} "
        f"at {args.expected_commit}."
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
