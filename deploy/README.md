# Deploying the website

The website is one Go binary (UI and tickets embedded). It runs on amd2 behind a
Cloudflare Tunnel, listens only on `127.0.0.1:8080`, and opens console shells on
amd1 and amd2 over SSH.

```
browser ── Cloudflare (Access login) ── tunnel ── devlab :8080 ──ssh──► amd1 (over WireGuard)
                                                           └──ssh──► amd2 (localhost)
```

## Day to day

Push to `main`. `.github/workflows/deploy.yml` runs `go vet` and `go test`, builds
the UI and the binary, then sends the binary to amd2 over SSH. The server runs
`devlab-deploy`, which swaps the binary, restarts the service, waits for
`/healthz`, and puts the old binary back if it does not answer.

## One-time setup

1. **Deploy key.** Create a key pair just for CI: `ssh-keygen -t ed25519 -N '' -f deploy_key`.
2. **GitHub secrets.** `DEPLOY_HOST` (amd2's address), `DEPLOY_SSH_KEY` (the private key),
   `DEPLOY_KNOWN_HOSTS` (output of `ssh-keyscan -t ed25519 <host>`).
3. **Sign-in.** Either Cloudflare Access (no password; the server checks Cloudflare's signed token)
   or a password. For Access, create a self-hosted Access application for the hostname with an
   "allow" policy for your email, and note the team name and the application's AUD tag.
   For a password, run `go run ./cmd/devlab hash-password` on your own machine and keep the hash.
4. **On amd2 as root**, with this folder copied over:
   `DEPLOY_PUBKEY="$(cat deploy_key.pub)" ACCESS_TEAM=<team> ACCESS_AUD=<aud> bash setup-server.sh`
   (or `ADMIN_HASH='<hash>'` instead of the two ACCESS variables). It prints the console public key.
5. **On amd1 and amd2 as root**:
   `CONSOLE_PUBKEY="<that key>" ALLOW_FROM="<address amd2 connects from>" bash setup-console-user.sh`
   (amd1 sees amd2 as its WireGuard address; amd2 sees itself as `127.0.0.1`).
6. **Pin host keys** on amd2: `ssh-keyscan -t ed25519 10.99.0.2 127.0.0.1 >> /etc/devlab/known_hosts`.
   The server refuses any machine whose key is not listed.
7. **Cloudflare.** Add a public hostname to the amd2 tunnel pointing at `http://127.0.0.1:8080`
   (ingress rule plus a proxied CNAME to `<tunnel id>.cfargotunnel.com`). Keep the Access
   application on that hostname.
8. Push to `main`. The first deploy starts the service.

## Security notes

A console is a shell with sudo on a real server, so the login matters.
Layers: Cloudflare Access in front (the server also verifies its signed token, so a forged
header gets nothing), or the admin password (bcrypt, rate limited) in password mode, and a
console key that only works from the website's address. The site refuses
cross-origin requests, and a console never runs a command by itself: the
"Paste into" buttons put text on the prompt and wait for you to press Enter.
