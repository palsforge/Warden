# Check your download

Warden's Windows download is **not code-signed** (see the [code signing policy](code-signing-policy.md)),
so Windows can't tell you who made it. These steps let you check, yourself, that the file you have is
the one this repository's build workflow made from the published source.

## 1. Compare the checksum

Every release lists a `SHA256SUMS` file next to the downloads.

**Windows (PowerShell), in the folder with the download:**

```powershell
Get-FileHash .\warden.exe -Algorithm SHA256
```

Compare the long hexadecimal value with the `warden.exe` line in `SHA256SUMS`. They must match
exactly. (Case doesn't matter.)

**Linux:**

```sh
sha256sum -c SHA256SUMS --ignore-missing
```

It should print `OK` for the file you downloaded.

A matching checksum shows the file wasn't damaged on the way to you. It can't prove who made it on its
own: someone who could swap the file on the release page could swap `SHA256SUMS` too. Step 2 covers that.

## 2. Check where it was built (stronger)

For releases built after this was added, GitHub also stores a signed record of which commit and
workflow built each file (a build provenance attestation). With the [GitHub CLI](https://cli.github.com/):

```sh
gh attestation verify warden.exe --repo palsforge/Warden
```

A pass means the file was built by the workflow in this repository, from the commit it names. A failure,
or "no attestations found", means don't run it. Releases made before attestations were added don't
have one; use the checksum for those.

## 3. If Windows warns you

Because the file isn't signed, Windows SmartScreen may show "Windows protected your PC".

1. Click **More info**.
2. Click **Run anyway**.

Only do this after step 1 (and 2 if you can) has passed.

**Smart App Control:** if it is turned on, Windows blocks unsigned programs outright and the buttons
above don't appear. You can turn Smart App Control off (Windows Security → App & browser control →
Smart App Control settings), but check Microsoft's current guidance first, because turning it back on
has not always been possible without resetting Windows. If you'd rather not, wait for a signed release
(there is no date for one).
