# Code signing policy

Windows builds of Palsforge Warden are **not signed**. SignPath Foundation's free programme for
open-source projects asks for an established project (downloads, stars, a track record), and Warden
doesn't qualify yet. We aren't promising a date. Until a signing route is in place, each release
includes the SHA-256 checksums of its files and a GitHub build provenance attestation, built by this
repository's GitHub Actions workflow. [Check your download](verify-download.md) explains how to verify
both. The rules below apply as soon as signing starts.

## What is signed

Only `warden.exe` built by this repository's GitHub Actions workflow (`.github/workflows/build.yml`)
from a tagged commit on `main`. Nothing built on a personal machine is ever signed.

## Team roles

- **Committers and reviewers:** [palsforge](https://github.com/palsforge)
- **Approvers** (who approve each signing request): [palsforge](https://github.com/palsforge)

Every change reaches `main` through this repository. Code from outside contributors is reviewed
before it is merged.

## Privacy

This program will not transfer any information to other networked systems unless specifically
requested by the user or the person installing or operating it.

In practice: Warden talks to your own Palworld server on the same machine (its REST API), and,
only if you set them up, to the backup places and notification services you choose. It has no
telemetry, no update check and no account with us.
