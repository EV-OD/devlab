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
3. **Admin password hash.** On your own machine run `go run ./cmd/devlab hash-password`
   and keep the printed hash. The password is typed, never passed as an argument.
4. **On amd2 as root**, with this folder copied over:
   `DEPLOY_PUBKEY="$(cat deploy_key.pub)" ADMIN_HASH='<hash>' bash setup-server.sh`.
   It prints the console public key.
5. **On amd1 and amd2 as root**:
   `CONSOLE_PUBKEY="<that key>" ALLOW_FROM="<address amd2 connects from>" bash setup-console-user.sh`
   (amd1 sees amd2 as its WireGuard address; amd2 sees itself as `127.0.0.1`).
6. **Pin host keys** on amd2: `ssh-keyscan -t ed25519 10.99.0.2 127.0.0.1 >> /etc/devlab/known_hosts`.
   The server refuses any machine whose key is not listed.
7. **Cloudflare.** Add a public hostname to the amd2 tunnel pointing at `http://localhost:8080`,
   then protect that hostname with a Cloudflare Access policy that allows only you.
8. Push to `main`. The first deploy starts the service.

## Security notes

A console is a shell with sudo on a real server, so the login matters.
Three layers: Cloudflare Access in front, the admin password (bcrypt, rate limited),
and a console key that only works from the website's address. The site refuses
cross-origin requests, and a console never runs a command by itself: the
"Paste into" buttons put text on the prompt and wait for you to press Enter.
