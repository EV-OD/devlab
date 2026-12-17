---
id: 09
title: Rebuild everything from git
summary: Two servers and a Cloudflare account were built by typing hundreds of commands over eight tickets. Write that down as code, so that a replacement machine is one command, and a change made by hand shows up as a difference.
runs_on: amd1, amd2, cloudflare, github
asked_by: Dana, platform lead
minutes: 180
---

# Task 09: Rebuild everything from git

## 1. The ticket

> Last month a disk problem forced us to rebuild amd2. It took a day and a half, and
> when it was done the worker did not start because a firewall line was missing. Nobody
> could say what else was different. Everything we have built exists only as commands
> typed into terminals. Put the setup in git. I want to see when a machine differs from
> what we think it is, and I want a new machine to come out the same as the old one.

Why this matters: a server that was built by hand and then changed over time is a
**snowflake**: unique, undocumented, and impossible to reproduce. The cure is
**infrastructure as code**: describe the *desired state* in files, apply it with a tool
that makes reality match, and keep the files in version control.

Done means:
- A set of **Ansible** roles that configures amd1 and amd2 as they are after Task 08, with **no secrets in git**.
- Running the playbook a second time changes **nothing** (it is *idempotent*), and a manual edit on a server shows up as a diff before anything is changed.
- The Cloudflare setup (DNS, tunnel routes, Access, the R2 bucket) is described in **Terraform**, adopted *without* changing what already exists, with its state stored safely outside your laptop.
- A fresh Ubuntu machine, built only from the repository and a vault password, comes out configured.

Prerequisites: Tasks 01–08 are done or at least their configuration exists on the servers (the playbook describes what you have; skip a role for a task you did not do). On **your own computer** (`local$`): git, Python 3 with `pipx`, Terraform (or OpenTofu) 1.7 or newer, and SSH access to both servers (a key you can log in with as `ubuntu`). You also need any scratch Ubuntu 24.04 machine for the rebuild test (7.4): a Multipass or Lima VM on your computer is enough.

## 2. Before you touch anything

Write down what "the current state" is, because that is what you must reproduce. Look at what you did by hand:

```bash
amd1$ ls /etc/postgresql/16/main/conf.d/ /usr/local/bin /usr/local/sbin /etc/systemd/system | head -50
amd1$ sudo sed -n '1,200p' /etc/postgresql/16/main/pg_hba.conf | grep -vE '^\s*(#|$)'
amd1$ sudo iptables -S INPUT
amd1$ systemctl list-unit-files --state=enabled --no-legend | awk '{print $1}' | grep -vE '^(systemd|dbus|getty|snap)' | head -40
amd1$ sudo cat /etc/default/prometheus-node-exporter 2>/dev/null; id notes notes-deploy 2>&1 | head -2
amd2$ sudo iptables -S INPUT; ls /opt /etc/cloudflared-notes 2>&1 | head
```

| Command | What it tells you |
|---|---|
| `ls ... conf.d /usr/local/bin ...` | Files **you** created: the real list of things the machine depends on. Config in `/etc`, scripts in `/usr/local`, units in `/etc/systemd/system`. |
| `pg_hba.conf` without comments | The rules a person added by appending lines with `tee -a`. How many rules do you expect? Count them, and note duplicates: any you find were created by running a command twice. |
| `iptables -S INPUT` | The firewall as it is *now*. Remember that rules added with `iptables -I` are **not** saved and vanish at reboot. Which of your rules would survive a reboot? |
| `systemctl list-unit-files --state=enabled` | What starts at boot. |
| `id notes notes-deploy` | Accounts created by hand. |

This list is the "inventory" of a snowflake. The exercise is to turn it into code and then prove the code is right.

## 3. Attempt 1: put the commands in a shell script

The obvious move is to paste every command you ran into `setup-amd1.sh`, commit it, and call that automation.

```bash
local$ mkdir -p infra && cd infra
local$ cat > setup-amd1.sh <<'EOF'
#!/usr/bin/env bash
set -e
sudo useradd --system --no-create-home notes
sudo -u postgres psql -c "CREATE ROLE replicator LOGIN REPLICATION PASSWORD 'Sup3rSecret!'"
echo 'host replication replicator 10.99.0.1/32 scram-sha-256' | sudo tee -a /etc/postgresql/16/main/pg_hba.conf
printf 'wal_log_hints = on\nmax_slot_wal_keep_size = 5GB\n' | sudo tee /etc/postgresql/16/main/conf.d/replication.conf
sudo iptables -I INPUT 6 -i wg0 -s 10.99.0.1 -p tcp --dport 9100 -j ACCEPT
sudo systemctl restart postgresql@16-main
EOF
local$ git init -q . && git add setup-amd1.sh && git commit -q -m "setup script"
```

Run the script **twice** on amd1 (copy it over with the console's paste, or `ssh amd1 'bash -s' < setup-amd1.sh`). Look at what happens, and then at what it left.

## 4. What goes wrong

### Problem A: the second run fails halfway, or makes a mess

```
useradd: user 'notes' already exists
```

`set -e` stops at the first error, so everything below it never runs. Remove `set -e` and it carries on, with other consequences:

```bash
amd1$ sudo grep -c 'host replication replicator' /etc/postgresql/16/main/pg_hba.conf
amd1$ sudo iptables -S INPUT | grep -c 'dport 9100'
```

`tee -a` **appended** the same line again, and `iptables -I` inserted the same rule again. After ten runs there are ten of each. `CREATE ROLE` fails when the role exists (and with `ALTER ROLE` instead it would silently reset a password someone rotated). The restart at the bottom **always** runs: every execution of the script restarts PostgreSQL, a short outage for every database on amd1, even when nothing changed.

A script describes **steps**. What you want is a description of the **end state**, and a tool that works out which steps are needed to reach it, and does nothing if you are already there.

### Problem B: the password is in git

Look at the second line of the script: the replication password is in the file, and the repository is **public**. `git rm` does not help. The secret stays in every earlier commit, in everyone's clone, and in search engines' caches. The only fix is to **rotate** the password (change it everywhere) and treat the old one as published. Check what git remembers:

```bash
local$ git log -p --all -S'Sup3rSecret' --oneline
```

(`-S` finds commits that add or remove that exact string.) Rotating a leaked password is a bad day; not committing it is free. Undo the commit for now: `git reset --hard HEAD~1`, and note that if this had been pushed you would be rotating.

### Problem C: amd1 and amd2 are different

The two machines have different roles, addresses and packages. In a script that means `if [ "$(hostname)" = ... ]` branches, copied between scripts, and a script for each machine that slowly drifts away from the machine it describes.

### Problem D: nobody can see drift

Imagine that someone edited `/etc/postgresql/16/main/conf.d/replication.conf` by hand last week to test something. The script cannot tell you: it only knows how to *write*, not how to *compare*. You find out when something breaks, which is exactly the situation in the ticket.

### Problem E: the Cloudflare half cannot be scripted by commands you remember

The tunnel routes, DNS records and Access policies were clicked in the dashboard. There is no command history, and nobody wrote down which boxes were ticked. Imagine the account is lost or someone clicks the wrong delete: you would be rebuilding from memory and from Tasks 02 and 05.

## 5. Why these happened (the model to keep)

| Symptom | Root cause | Principle |
|---|---|---|
| Duplicated lines, failing second run | A script of steps, not a description of state | **Declarative** and **idempotent**: "this line exists", not "add this line" |
| Restart on every run | Side effects are unconditional | Only act when something **changed** (handlers) |
| Secret in git history | Code and secrets share a repository | Secrets live **encrypted** or outside git |
| Per-machine script copies | Behaviour is mixed with data | One set of roles; **variables** per machine |
| Drift unseen | A script cannot compare | A tool that can **check** (dry run with a diff) |
| Dashboard setup lost | Manual changes leave no record | Everything has a source of truth in git, and the tool **imports** what already exists |

Two tools, two jobs:

- **Ansible** configures machines over SSH: packages, files, users, services. It needs nothing installed on the servers except Python and SSH. You describe tasks using *modules* that are idempotent by design.
- **Terraform** (or OpenTofu) creates and updates *API-driven* things: DNS records, tunnels, buckets, policies. It keeps a **state** file recording what it manages, and compares code, state and reality.

## 6. Attempt 2: the better way

### 6.1 Ansible: the structure

```bash
local$ pipx install ansible-core
local$ ansible --version | head -1
local$ ansible-galaxy collection install community.postgresql ansible.posix community.general
local$ rm -rf infra && mkdir -p infra/ansible/{group_vars/all,host_vars,roles} && cd infra/ansible
```

`pipx` installs a Python tool in its own isolated environment. `ansible-core` is the engine; collections provide modules for specific things (here PostgreSQL, firewall and general helpers).

Give the machines names, not addresses, so the public repository never contains your IPs. In `~/.ssh/config` on **your computer**:

```
Host amd1
  HostName <amd1 public ip>
  User ubuntu
Host amd2
  HostName <amd2 public ip>
  User ubuntu
```

`ansible.cfg`:

```ini
[defaults]
inventory = inventory.yml
roles_path = roles
vault_password_file = .vault_pass
stdout_callback = yaml
interpreter_python = /usr/bin/python3
[privilege_escalation]
become = true
```

`inventory.yml`:

```yaml
all:
  children:
    db_primary:
      hosts:
        amd1:
    workers:
      hosts:
        amd2:
```

| Piece | Meaning |
|---|---|
| inventory | Which machines exist and into which groups they fall. Group names carry **roles in the architecture** ("database primary"), not host names: after a failover you can change one line. |
| `ansible.cfg` | Settings for this directory. `become = true` means "use sudo" for every task. |
| `.vault_pass` | A file holding the password that decrypts secrets (6.3). **Never committed.** |

Check that Ansible can reach both machines. This runs the `ping` module (not ICMP: it logs in and runs Python):

```bash
local$ echo 'choose-a-long-passphrase' > .vault_pass && chmod 600 .vault_pass
local$ printf '.vault_pass\n*.retry\n' >> ../../.gitignore
local$ ansible all -m ping
```

### 6.2 The first role: files that are exactly right

The primary's PostgreSQL settings from Tasks 03, 05 and 08, as a role. `roles/postgres/tasks/main.yml`:

```yaml
- name: PostgreSQL settings for this lab
  ansible.builtin.template:
    src: lab.conf.j2
    dest: /etc/postgresql/16/main/conf.d/lab.conf
    owner: postgres
    group: postgres
    mode: "0644"
  notify: restart postgresql

- name: pg_hba rules managed by Ansible
  ansible.builtin.blockinfile:
    path: /etc/postgresql/16/main/pg_hba.conf
    marker: "# {mark} ANSIBLE MANAGED: lab"
    block: |
      {% for r in pg_hba_rules %}
      {{ r }}
      {% endfor %}
  notify: reload postgresql

- name: Role replicator exists
  community.postgresql.postgresql_user:
    name: replicator
    role_attr_flags: LOGIN,REPLICATION
    password: "{{ vault_replicator_password }}"
    encrypted: true
  become_user: postgres
  no_log: true
```

`roles/postgres/templates/lab.conf.j2`:

```
# Managed by Ansible: changes made here by hand will be reported and overwritten.
listen_addresses = '{{ pg_listen_addresses }}'
wal_log_hints = on
max_slot_wal_keep_size = 5GB
```

`roles/postgres/handlers/main.yml`:

```yaml
- name: reload postgresql
  ansible.builtin.service:
    name: postgresql@16-main
    state: reloaded

- name: restart postgresql
  ansible.builtin.service:
    name: postgresql@16-main
    state: restarted
  when: allow_restart | default(false) | bool
```

`host_vars/amd1.yml` and `group_vars/all/main.yml` (**data**, kept apart from the logic):

```yaml
# host_vars/amd1.yml
pg_listen_addresses: "localhost,10.99.0.2"
pg_hba_rules:
  - "host notes notes_worker 10.99.0.1/32 scram-sha-256"
  - "host replication replicator 10.99.0.1/32 scram-sha-256"
```

| Idea | What to notice |
|---|---|
| `template` | Renders a file from a Jinja2 template (`{{ variable }}`, `{% for %}`) and writes it only if its content differs. Running it twice leaves the file untouched (and doesn't touch its modification time). |
| `blockinfile` with `marker` | Manages one *block* inside a file that Ansible does **not** own entirely (the stock `pg_hba.conf`). The marker comments are how it finds its block next time: it replaces instead of appending, which fixes Problem A. |
| `postgresql_user` | Creates or updates the role. Compared with `CREATE ROLE`, it is idempotent. It sets the password every time, so on a rotated password it brings it back to the vault value. |
| `no_log: true` | Hides this task's arguments and results from the output: otherwise the password would be printed in the console and, in CI, in the job log. |
| `notify` / handlers | A handler runs **once, at the end, and only if a task that notifies it changed something**. This is how a restart happens only when it must. |
| `allow_restart` | A restart is an outage. The handler is skipped unless you pass `-e allow_restart=true`: a safety catch you can lift during a maintenance window. (If a restart-needing setting changed and you skipped the restart, `pending_restart` in `pg_settings` tells you.) |
| variables in `host_vars` | The role is the same everywhere; the data differs per machine. |

The playbook that applies it, `site.yml`:

```yaml
- hosts: db_primary
  roles: [postgres]
- hosts: workers
  roles: []
```

### 6.3 Secrets: encrypted, in the same repository

```bash
local$ ansible-vault create group_vars/all/vault.yml
```

It opens your editor. Put the secrets there, as ordinary YAML:

```yaml
vault_replicator_password: "the-real-password"
```

Save and look at the file: it is AES-256 encrypted text beginning `$ANSIBLE_VAULT;1.1;AES256`. It **is safe to commit**; the key is `.vault_pass`, which is not. `ansible-vault edit`, `view` and `rekey` change or inspect it. Two rules make it work in practice: variable names start with `vault_` so you can tell at a glance which come from the encrypted file, and tasks that use them carry `no_log: true`. (Task 10 compares this with SOPS and age, which encrypt only the *values*, so diffs stay readable.)

Put the vault password in your password manager. If you lose it, the file is gone: that is the same lesson as the `age` key in Task 05.

### 6.4 Look before you leap: check mode and diff

```bash
local$ ansible-playbook site.yml --check --diff
```

| Flag | Meaning |
|---|---|
| `--check` | A dry run: say what **would** change, change nothing. (Modules that cannot predict, such as `command`, are skipped.) |
| `--diff` | Show the textual difference for files, in `diff -u` style. |

The first run against amd1 shows everything it would change: your hand-made files vs. the template. Read it. **This is the drift report.** Differences are of two kinds: places where the code is wrong (fix the role), and places where the server has something unrecorded (decide, then record it). Iterate until the report shows only changes you want. Then apply:

```bash
local$ ansible-playbook site.yml
local$ ansible-playbook site.yml
```

The first run prints `changed=N`; the **second must say `changed=0`**. That is idempotence, proven. If a task keeps reporting `changed`, it is not idempotent (usually a `command:` or a template with a timestamp), and it will cause an unwanted restart or noise in every future report.

(Where a restart was needed, run once with `-e allow_restart=true` in a window you agreed. Check `SELECT name, pending_restart FROM pg_settings WHERE pending_restart;` first.)

### 6.5 More roles, the same pattern

Write the others from your Tasks the same way. Each one is five to twenty lines. A short list, with the trap to avoid in each:

| Role | Modules | The trap |
|---|---|---|
| `node_exporter` (both) | `apt`, `template` for `/etc/default/prometheus-node-exporter`, `service` | The listen address is a **host variable** (`10.99.0.2:9100` on amd1, `127.0.0.1:9100` on amd2). The systemd ordering drop-in is a `copy` with `content:`, and a `systemd` task with `daemon_reload: true` when it changed. |
| `firewall` (amd1, amd2) | `ansible.builtin.iptables` + `iptables-persistent` or a `netfilter-persistent` save | `iptables -I` rules vanish at reboot (Section 2). A rule in Ansible is added once (it checks), **and** saved so it persists. Put your rule *before* the REJECT with `action: insert` and `rule_num`, or you will lock out your own service. |
| `docker_stack` (both) | `apt` (`docker.io`, `docker-compose-v2`), `file`, `template` for `compose.yaml` | See below: Ansible and your release pipeline **both want to own `.env`**. |
| `deploy_user` (both) | `user`, `copy` (sudoers with `validate: visudo -cf %s`), `authorized_key` | A broken sudoers file locks you out of `sudo`. `validate:` checks the new file **before** it replaces the old one. |
| `backups` (amd1) | `copy` for the scripts, `systemd` unit/timer templates, `postgresql_set` for `archive_mode` | `archive_mode` needs a restart: use the `allow_restart` switch. The credentials file is rendered from vault variables with mode `0640`, `no_log` on the task. |
| `monitoring` (amd2) | `apt`, `template` for Prometheus, Alertmanager, rules | Run `promtool check config` as the template's `validate:` so a typo does not take Prometheus down on reload. |

**Who owns `.env`?** Task 06's release script rewrites the `IMAGE=` line of `/opt/notes-stack/.env` on every release. If an Ansible `template` writes the whole `.env`, the next playbook run **puts the old image back**: a deploy is silently rolled back by your configuration tool. Split the ownership:

```yaml
- name: UID and GID lines, owned by Ansible
  ansible.builtin.lineinfile:
    path: /opt/notes-stack/.env
    regexp: '^{{ item.key }}='
    line: "{{ item.key }}={{ item.value }}"
  loop: "{{ stack_env | dict2items }}"

- name: Does the file already have an IMAGE line?
  ansible.builtin.command: grep -q '^IMAGE=' /opt/notes-stack/.env
  register: has_image
  failed_when: false
  changed_when: false
  check_mode: false

- name: Starting IMAGE, written once and then left alone
  ansible.builtin.lineinfile:
    path: /opt/notes-stack/.env
    line: 'IMAGE={{ initial_image }}'
  when: has_image.rc != 0
```

The first task owns the UID and GID lines and keeps rewriting them to the declared values. The second only runs when `IMAGE=` is **missing**: after that, the release script of Task 06 owns the line, and the playbook never touches it again. The rule: **one owner per setting**. Write down who owns what.

Add each role to `site.yml`, run `--check --diff` first, fix, apply, run again and look for `changed=0`.

### 6.6 Terraform: describe Cloudflare, and adopt what exists

Create a **scoped** API token: Cloudflare dashboard → *My Profile* → *API Tokens* → *Create Token* → custom, with permissions: **Account / Cloudflare Tunnel: Edit**, **Account / Access: Apps and Policies: Edit**, **Zone / DNS: Edit** (limited to the one zone) and **Account / Workers R2 Storage: Edit** (if you manage the bucket). Not the global API key: that one can do everything and cannot be narrowed.

State needs a home. Terraform records what it manages in a **state file**; if you lose it, Terraform forgets that it owns things. Make a private R2 bucket `devlab-tfstate` and an API token for it, **Object Read & Write**, scoped to that bucket (as in Task 05).

`infra/cloudflare/versions.tf`:

```hcl
terraform {
  required_version = ">= 1.7"
  required_providers {
    cloudflare = {
      source  = "cloudflare/cloudflare"
      version = "~> 4.52"
    }
  }

  backend "s3" {
    bucket = "devlab-tfstate"
    key    = "cloudflare/terraform.tfstate"
    region = "auto"
    endpoints = { s3 = "https://<account id>.r2.cloudflarestorage.com" }

    skip_credentials_validation = true
    skip_region_validation      = true
    skip_requesting_account_id  = true
    skip_metadata_api_check     = true
    skip_s3_checksum            = true
    use_path_style              = true
  }
}

variable "account_id" { type = string }
variable "zone_id"    { type = string }
provider "cloudflare" {}   # reads CLOUDFLARE_API_TOKEN
```

| Piece | Meaning |
|---|---|
| `version = "~> 4.52"` | Accept 4.52 or any later 4.x, never 5.x. The provider's **major** versions have renamed resources and changed arguments; an unpinned provider makes `terraform init` on another day produce a different result. (Check the provider docs for the version you choose; if you use 5.x the resource names differ from the ones below.) |
| `backend "s3"` | Store state in an S3-compatible bucket. R2 speaks that protocol, so the `skip_*` and `use_path_style` lines turn off AWS-only checks. |
| no locking here | The S3 backend's classic locking uses a DynamoDB table that R2 does not have. You will serialize runs in CI instead (6.8). |
| `variable account_id` | Account and zone IDs come from the environment (`TF_VAR_account_id`), not from a committed file, so they stay out of a public repository. |

Export the credentials in your shell (they are read by Terraform, never written down):

```bash
local$ export CLOUDFLARE_API_TOKEN='...'            # the scoped token above
local$ export AWS_ACCESS_KEY_ID='...' AWS_SECRET_ACCESS_KEY='...'   # R2 token for the state bucket
local$ export TF_VAR_account_id='...' TF_VAR_zone_id='...'
local$ cd infra/cloudflare && terraform init
```

### 6.7 Adopt, don't recreate

Everything already exists. **Never** write config and run `apply`: Cloudflare refuses duplicate DNS records ("an identical record already exists"), and a naive `cloudflare_zero_trust_tunnel_cloudflared` would try to create a second tunnel. Instead, describe the existing thing and **import** it into the state. Terraform 1.5+ can do it in code and even draft the configuration for you.

`imports.tf`:

```hcl
import {
  to = cloudflare_record.notes
  id = "${var.zone_id}/<dns record id of notes.sevenx.com.np>"
}
import {
  to = cloudflare_zero_trust_tunnel_cloudflared_config.notes
  id = "${var.account_id}/<tunnel id of notes-amd1>"
}
```

Find the IDs through the API or the dashboard URL of each object (for a record: `GET /zones/<zone>/dns_records?name=notes.sevenx.com.np`). Then:

```bash
local$ terraform plan -generate-config-out=generated.tf
```

| Piece | Meaning |
|---|---|
| `import { to, id }` | "The thing at `id` should be managed as this resource address." Nothing is created; the state gets an entry. |
| `-generate-config-out=generated.tf` | Terraform reads the live objects and writes resource blocks that match them. **It is a draft**: clean it up (remove computed or default attributes, replace hard-coded IDs by variables or references), and keep it as your real configuration. |
| the goal of the plan | After you clean up, `terraform plan` must say **`No changes.`** That proves your code describes reality. Any difference is either a mistake in the code, or an unrecorded setting. |

Do the same for the other objects: the Access application and its policy, the `lab` DNS record, and the R2 bucket. Resource types you will meet: `cloudflare_record`, `cloudflare_zero_trust_tunnel_cloudflared_config`, `cloudflare_zero_trust_access_application`, `cloudflare_zero_trust_access_policy`, `cloudflare_r2_bucket`. Read each one's page in the provider documentation for your version: the import ID format is on the last lines of each page, and differs per resource.

```bash
local$ terraform fmt && terraform validate
local$ terraform plan
```

When the plan is clean (`No changes`), the file `imports.tf` has done its job; delete it. Commit the configuration (not the state: that is in R2).

**Do not import the tunnel secret into the repository.** The state contains the secrets of the resources it manages (for a tunnel created by Terraform, its token). That is why the state bucket is private, why its token is scoped to one bucket, and why you must **never commit `terraform.tfstate` or a `*.tfvars` with credentials**:

```bash
local$ printf '.terraform/\n*.tfstate*\n*.tfvars\ncrash.log\ngenerated.tf.bak\n' >> ../../.gitignore
local$ git status --short
```

### 6.8 Plans in CI, applies on merge

A pull request should show the plan; only a merge should apply. `.github/workflows/cloudflare.yml`:

```yaml
name: Cloudflare
on:
  pull_request:
    paths: ["infra/cloudflare/**"]
  push:
    branches: [main]
    paths: ["infra/cloudflare/**"]

concurrency:
  group: cloudflare-state
  cancel-in-progress: false

permissions:
  contents: read

env:
  TF_VAR_account_id: ${{ vars.CF_ACCOUNT_ID }}
  TF_VAR_zone_id: ${{ vars.CF_ZONE_ID }}
  CLOUDFLARE_API_TOKEN: ${{ secrets.CLOUDFLARE_API_TOKEN }}
  AWS_ACCESS_KEY_ID: ${{ secrets.TFSTATE_KEY_ID }}
  AWS_SECRET_ACCESS_KEY: ${{ secrets.TFSTATE_KEY_SECRET }}

jobs:
  plan:
    runs-on: ubuntu-latest
    defaults: { run: { working-directory: infra/cloudflare } }
    steps:
      - uses: actions/checkout@v4
      - uses: hashicorp/setup-terraform@v3
        with: { terraform_version: "1.9.8" }
      - run: terraform init -input=false
      - run: terraform fmt -check
      - run: terraform validate
      - run: terraform plan -input=false -lock=false -no-color

  apply:
    if: github.event_name == 'push'
    needs: plan
    runs-on: ubuntu-latest
    environment: infrastructure
    defaults: { run: { working-directory: infra/cloudflare } }
    steps:
      - uses: actions/checkout@v4
      - uses: hashicorp/setup-terraform@v3
        with: { terraform_version: "1.9.8" }
      - run: terraform init -input=false
      - run: terraform apply -input=false -auto-approve -lock=false
```

| Piece | Why |
|---|---|
| `concurrency` | Two runs against the same state at once can corrupt it, and the bucket has no lock. One at a time, in order. |
| `-lock=false` | The S3 lock table does not exist on R2, so do not ask for one (it would fail). The `concurrency` group is your substitute. |
| `environment: infrastructure` | In GitHub: *Settings → Environments → infrastructure → Required reviewers*. The apply job **waits for a human to approve** it. A plan is read-only, an apply changes production. |
| `-input=false` | Never prompt: a prompt in CI hangs until the job times out. |
| pinned `terraform_version` | The same reason as the provider pin. |
| `vars.` vs `secrets.` | Account and zone IDs are configuration, not secrets: non-secret **variables**; the tokens are secrets. |

Set the secrets and variables in the repository settings (*Secrets and variables → Actions*).

### 6.9 Drift, on purpose

Change something in the Cloudflare dashboard by hand (the TTL of the `notes` record, or the Access session duration), and then:

```bash
local$ terraform plan
```

The plan shows the difference: code says X, reality says Y, and Terraform proposes to put X back. That is **drift detection**. You decide each time: if the change was a mistake, apply (revert it); if it was right, change the code and commit. Do not let it linger: schedule `terraform plan -detailed-exitcode` (exit code 2 means differences) in CI on a timer and have it fail loudly.

## 7. Prove it works

### 7.1 Idempotence

```bash
local$ ansible-playbook site.yml
local$ ansible-playbook site.yml | grep -E 'changed=|failed='
local$ cd ../cloudflare && terraform plan | tail -2
```

Both second runs report **no changes**.

### 7.2 A hand edit is caught

On amd1, make a change the way a human in a hurry would:

```bash
amd1$ echo '# tweak' | sudo tee -a /etc/postgresql/16/main/conf.d/lab.conf
amd1$ echo 'host all all 0.0.0.0/0 scram-sha-256' | sudo tee -a /etc/postgresql/16/main/pg_hba.conf
local$ ansible-playbook site.yml --check --diff
```

The first edit appears in the diff for `lab.conf` (managed file). The second is **outside** the managed block, so the diff does not show it: Ansible manages only what it owns. That is a real limit of `blockinfile`: for a file where no unmanaged line is acceptable, make Ansible own the **whole** file with `template` (and ship the stock lines inside it). For `pg_hba.conf`, decide which you want. Revert your edit by running the playbook for the managed one and deleting the other by hand: `sudo sed -i '/0\.0\.0\.0\/0/d' /etc/postgresql/16/main/pg_hba.conf`.

### 7.3 A reboot keeps the firewall

```bash
amd2$ sudo iptables -S INPUT | grep -c wg0
amd2$ sudo reboot
amd2$ sudo iptables -S INPUT | grep -c wg0
```

(Reconnect after about a minute.) The count must be the **same** before and after. If it dropped to 0, the rule exists in your role but is not persisted: fix the `firewall` role, apply, and try again.

### 7.4 The rebuild

Start a fresh Ubuntu 24.04 machine. With Multipass on your computer:

```bash
local$ multipass launch 24.04 --name lab-test --memory 2G --disk 10G
local$ multipass info lab-test | grep IPv4
local$ multipass exec lab-test -- bash -c 'cat >> ~/.ssh/authorized_keys' < ~/.ssh/id_ed25519.pub
```

(`multipass exec NAME -- cmd` runs a command in the VM; here it appends your public key. Check the key name you use.) Add `Host lab-test` to `~/.ssh/config` with the VM's IP and `User ubuntu`, then a group in the inventory:

```yaml
    test:
      hosts:
        lab-test:
```

Give `lab-test` the variables of `amd2` (via `host_vars/lab-test.yml`, or put it in the `workers` group), and run:

```bash
local$ ansible-playbook site.yml -l lab-test
local$ ansible-playbook site.yml -l lab-test | grep -E 'changed=|failed='
```

The first run builds the machine from nothing. The second reports `changed=0`. A role that fails here has a **hidden dependency** on something typed by hand earlier: a package, a directory, an ordering. This is the most valuable test of the whole task. Fix each failure **in the role**, and re-run from scratch (`multipass delete lab-test && multipass purge`, launch again) until a fresh machine converges the first time. Record how long that took: it is your new "time to rebuild a worker".

If your computer cannot run an x86 image of the lab (for example an Apple-silicon Mac running an ARM VM), roles that pull the `amd64` application image will fail to *start* the containers: tag those tasks (`tags: [containers]`) and run the test with `--skip-tags containers`. Everything else, about 90 % of the setup, still proves the rebuild.

## 8. What is still wrong (the next tickets)

| Leftover problem | Why it hurts | Ticket |
|---|---|---|
| The vault password lives on your computer | One person, one laptop; a shared secret still has to be handed over safely | 10 |
| Ansible runs from a laptop | No log of who ran what, and only when someone remembers. Run it in CI with approval, like Terraform | 10 |
| The servers themselves (the VMs, the networks, the Oracle security lists) are not code | Terraform's Oracle provider could create them; you managed only Cloudflare | later |
| Provider and Terraform versions need upgrading deliberately | A pinned version is also a stale one | 12 |
| Terraform state has no lock | CI serialises, but two humans on laptops can still collide | 12 |
| WireGuard keys are on disk and unmanaged | A rebuilt machine has a new private key and must be introduced to its peer | 10 |
| Anything on the machine not in code is lost on rebuild | The test in 7.4 only proves what you wrote down. Data (the database) comes back from Task 05's backups, not from Ansible | 12 |
| Configuration is pushed, not enforced | Drift between runs is possible. A scheduled `--check` job reports it | 12 |

## 9. Read more

- Ansible getting started and concepts (inventory, playbooks, modules, idempotence): https://docs.ansible.com/ansible/latest/getting_started/index.html
- Handlers: https://docs.ansible.com/ansible/latest/playbook_guide/playbooks_handlers.html
- `--check` and `--diff` modes: https://docs.ansible.com/ansible/latest/playbook_guide/playbooks_checkmode.html
- Vault: https://docs.ansible.com/ansible/latest/vault_guide/index.html
- `ansible.builtin.template`, `blockinfile`, `lineinfile`, `copy` (`validate`, `force`): https://docs.ansible.com/ansible/latest/collections/ansible/builtin/
- `community.postgresql` collection: https://docs.ansible.com/ansible/latest/collections/community/postgresql/
- `ansible.posix` / `community.general` (firewall, sysctl, ufw and more): https://docs.ansible.com/ansible/latest/collections/ansible/posix/
- Terraform import blocks and generated configuration: https://developer.hashicorp.com/terraform/language/import and https://developer.hashicorp.com/terraform/language/import/generating-configuration
- Terraform state and why it is sensitive: https://developer.hashicorp.com/terraform/language/state and https://developer.hashicorp.com/terraform/language/state/sensitive-data
- The S3 backend: https://developer.hashicorp.com/terraform/language/backend/s3
- Cloudflare Terraform provider and its docs per version: https://registry.terraform.io/providers/cloudflare/cloudflare/latest/docs
- R2 as a Terraform backend (Cloudflare's guide): https://developers.cloudflare.com/terraform/advanced-topics/remote-backend/
- Cloudflare API tokens and permission groups: https://developers.cloudflare.com/fundamentals/api/get-started/create-token/
- GitHub Actions environments and required reviewers: https://docs.github.com/actions/deployment/targeting-different-environments/using-environments-for-deployment
- OpenTofu (the open-source Terraform fork, drop-in for this task): https://opentofu.org/docs/
- Multipass: https://multipass.run/docs

## 10. Undo (return to the end of Task 08)

Nothing here changed the lab's behaviour if the playbook only restates what you had; the undo is to stop *managing* it:

```bash
local$ cd infra/cloudflare && terraform state list
local$ terraform state rm <each address>      # stop managing: this deletes only the state entry, not the Cloudflare object
local$ multipass delete lab-test && multipass purge
```

`terraform state rm` is the safe way out: it removes an object from Terraform's care **without destroying it**. Do not run `terraform destroy`: it would delete the real DNS records, routes and the Access application. Remove the workflow, the `devlab-tfstate` bucket and the tokens (the Terraform API token and the state token) in Cloudflare, and the repository secrets and variables. On the servers, remove the "ANSIBLE MANAGED" block from `pg_hba.conf` if you want the file as it was before; everything else is the same as you left it.
