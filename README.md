# baky

Terminal tool for backing up the configuration files of the GRID Research Group infrastructure. It watches configuration folders (Firewall, VPN, DNS...) and records every change as a commit in a Git repository, with history, a line-by-line `diff`, and validated restores of any earlier version.

baky is only for small configuration files. Virtual machines and their data are backed up with the XCP-ng tools (snapshots and XAPI), which also cover what baky leaves out of Git on purpose, such as private keys.

It is written in Go with [Bubble Tea](https://github.com/charmbracelet/bubbletea). It is a single program with two modes: a terminal interface (TUI) for the administrator and a background service that makes the automatic backups.

Project developed as part of the **MAGITI** degree project: *Modelo de Automatización para la Gestión de la Infraestructura de TI del Grupo de Investigación GRID* (Automation Model for the IT Infrastructure Management of the GRID Research Group).

## Origin

baky grew out of three tools that used to be installed and maintained separately:

| Original tool | What it did | Where it ended up in baky |
|---|---|---|
| `baky` | File backup to `tar.gz` and restore | Removed: VMs and their data are backed up with XCP-ng |
| [`magiti-config-backup`](https://github.com/MiguelFVasquez/magiti-config-backup) | Bash daemon that versioned configurations in Git | `internal/gitbackup`, rewritten in Go |
| [`magiti-backup-tui`](https://github.com/MiguelFVasquez/magiti-backup-tui) | TUI to control that daemon | *Config backup* and *Service* menus |

The administrator now installs a single binary, a single service and edits a single configuration file.

## Usage

```
baky                               Opens the terminal interface
baky daemon                        Runs the automatic backups (used by systemd)
baky import-magiti <config.json>   Imports the watched folders of the magiti-config-backup daemon
baky help                          Shows the help
```

### Interface menus

```
BAKY
  Config backup   Watched folders · Change history · Repository
  Service         Service status · Live logs
  Help
  Quit
```

Common keys: `↑/↓` or `k/j` to navigate, `enter` to select, `esc` to go back, `?` for help and `q` to quit.

The automatic backups are run by the service, not by the interface: you can close the TUI without interrupting them. Changes made from the TUI (watching a new folder, changing a command) are applied by the service by itself, without restarting it.

## Quick install

```bash
git clone https://github.com/Josedzzz/baky.git
cd baky
go build -o baky ./cmd
sudo install -m 0755 baky /usr/local/bin/baky
```

Requirements: Go 1.24 or later to build, `git` for the config backup and `systemd` for the service.

The full installation (service, permissions and config repository) is in [docs/installation.md](docs/installation.md).

## How it works

### Config backup

Each watched folder is mapped to a folder inside the config repository (for example `/etc/openvpn` → `vpn`). When a file changes, the service copies it to the repository, creates one commit per file and pushes it to the remote:

```
auto-backup: updated nat.conf (2026-07-24 21:46:14)
auto-backup: deleted config-test.conf (2026-07-24 21:39:09)
```

In addition:

- On startup it syncs everything: changes made while the service was stopped are not lost.
- It ignores editor temporary files (`*.swp`, `*~`, `4913`).
- If the push to the remote fails, the commits stay in the local repository and the push is retried.
- If a watched folder stops being accessible, what was already backed up is kept.

#### Keeping secrets out of the repository

The config repository is pushed to a remote, so baky never backs up:

- files and folders with the usual names of keys and secrets: `*.key`, `*.pem`, `*.p12`, `*.pfx`, `*.jks`, `*.keystore`, `*.kdbx`, `id_rsa`, `id_dsa`, `id_ecdsa`, `id_ed25519`, `shadow`, `gshadow`, `*.secret`, `*.secrets` and the folders `pki/`, `private/` and `secrets/`;
- any file that holds a private key, whatever its name: PEM and OpenSSH keys, and OpenVPN static keys, including those inlined in a `.conf`. The log says which files were left out.

`x` in *Watched folders* adds more patterns to a folder, separated by commas: `*.bak` matches a name in any subfolder, `keys/` a whole folder, and `certs/server.crt` that path inside the watched folder.

Excluded files are not backed up by baky at all: they rely on the backups of the machine itself, made with XCP-ng.

A file that was backed up before it was excluded is removed from the repository, but earlier commits, and the remote, still hold it. If it is a secret, change it. Erasing it from the history needs a rewrite of the repository, with a tool such as `git filter-repo`.

The validation and the restore still see the excluded files: they are read from the watched folder, never from the repository.

#### Validating every change

Each watched folder can have two optional commands, set with `c` in *Watched folders*. `{dir}` is replaced by the folder that holds the configuration:

| Command | Example with Shorewall | When it runs |
|---|---|---|
| Validation | `sudo -n shorewall check {dir}` | After every detected change, and before a restore |
| Apply | `sudo -n shorewall try {dir}` | Only when a file is restored from the history, and restore is turned on |

When a change does not pass validation, baky still backs it up (the backup reflects what is on disk), but marks it: the commit ends with `[validation failed]`, stores the validator's error, shows up in red in the history and leaves a warning in the log. This way a syntax error is known a few seconds after it is saved, before anyone restarts the service.

baky never applies a change it detects on its own: it only validates it.

The commands run exactly as written, without a shell. If they need privileges they must start with `sudo -n`, and the service user must have that permission without a password (see [docs/installation.md](docs/installation.md)).

#### Comparing, exporting and restoring an earlier configuration

In *Config backup → Change history* each line is a backed-up change. When you pick one with `enter`, baky compares the current file with the version saved in that change and shows what restoring it would do:

```
── Changes from line 1 of the current file ──
  -A INPUT -p tcp --dport 22 -j ACCEPT
- -A INPUT -p tcp --dport 8080 -j ACCEPT      current line that is removed
+ -A INPUT -p tcp --dport 80 -j ACCEPT        line that comes back
  -A INPUT -p tcp --dport 443 -j ACCEPT
```

By default baky only backs up: it does not write an earlier version back. `e` exports the version to `~/.config/baky/exports/<commit>/<folder>/<file>`, to deploy it with the tool that manages the machine. That keeps a single way of changing the machine; in the MAGITI lab it is `./magiti desplegar perimetro`.

Restore is turned on with `"restore": true` in `config.json`; the interface does not offer it on purpose, and the main menu shows whether it is on. Then `r` restores the version, after confirmation. If the folder has validation and apply commands, the restore does not touch the real configuration until it knows it is good:

1. It copies the folder to a temporary directory and puts the version to restore there.
2. It runs the validation on that copy. If it fails, it stops.
3. It runs the apply command on that copy. If it fails, it stops. Before this step, baky checks that it will be able to write the file, so a version is never put into service when it cannot be installed.
4. Only then does it write the file to the watched folder, keeping its owner and permissions. If the user cannot write there, it writes the file through `sudo` with the `baky-install` helper, which only writes inside the folders listed in `/etc/baky/restore-dirs`.

If the file still cannot be written after the apply command ran, the interface says the restore is incomplete: the running configuration no longer matches the file. The apply command and the sudo rules a restore needs are described in [docs/installation.md](docs/installation.md).

The service detects the restore and records it as one more change, so it can also be undone. If the chosen change deleted the file, it holds no version to restore: pick an earlier one.

The config repository is a dedicated repository, separate from the code. At GRID it is [`grid-config-data`](https://github.com/MiguelFVasquez/grid-config-data).

Commits made before the messages were translated to English (`auto-backup: actualizado ...`, `[validación fallida]`) still show up in the history, and invalid ones are still marked.

## Files

They all live in `~/.config/baky/` of the user that runs baky. The `BAKY_CONFIG` variable lets you use another location for `config.json`; the other files go next to it.

| File | Contents |
|---|---|
| `config.json` | Settings: repository and watched folders |
| `baky.log` | Activity log of the service |

Example `config.json`:

```json
{
  "config_backup": {
    "repo_dir": "/home/grid/grid-config-data",
    "branch": "main",
    "restore": false,
    "watches": [
      { "source": "/etc/openvpn", "dest": "vpn" },
      {
        "source": "/etc/shorewall",
        "dest": "firewall",
        "check": "sudo -n shorewall check {dir}",
        "apply": "sudo -n shorewall try {dir}"
      }
    ]
  }
}
```

You don't need to edit it by hand: everything is configured from the interface.

## Project structure

```
baky/
├── cmd/main.go            Entry point: TUI, daemon and import
├── internal/
│   ├── gitbackup/         Versioned config backup in Git
│   ├── daemon/            Service: runs the backup and reloads the configuration
│   ├── service/           Control of the systemd service
│   ├── config/            Configuration shared by the TUI and the service
│   ├── logging/           Writing and reading the service log
│   ├── watch/             Recursive folder watching (fsnotify)
│   ├── textdiff/          Line-by-line comparison of two versions of a file
│   └── tui/               Terminal interface, one file per screen
├── deploy/                systemd unit, sudoers rule and the baky-install helper
└── docs/                  Installation and test logs
```

The code, the interface and the documentation are all in English.

## Testing

### Automated tests

```bash
go test ./...          # all tests
go test -race ./...    # also detects race conditions
go vet ./...           # static analysis
```

They do not use the network or touch the real configuration: each test works in temporary folders, and the config backup is tested against a local Git repository that acts as the remote.

| Package | What its tests cover |
|---|---|
| `internal/gitbackup` | Creating, modifying, deleting and renaming files; subfolders; moved folders; temporary files; push failure and retry; excluded files and secrets; validating every change; comparing and restoring an earlier version with prior validation |
| `internal/daemon` | The whole service and a live configuration change |
| `internal/config` | Saving, dropping old settings, damaged file, watched folders, exclude patterns |
| `internal/tui` | Navigating the menus and the main flows, by sending keys to the model |
| `internal/logging`, `internal/watch`, `internal/textdiff` | Log format and reading; recursive watching; line-by-line comparison |

### Manual testing without installing anything

You can test everything in a temporary folder, without systemd, without `sudo` and without touching `~/.config/baky`. The `BAKY_CONFIG` variable makes baky use a separate configuration.

**1. Prepare the test environment**

```bash
go build -o baky ./cmd

export TEST=/tmp/baky-test
export BAKY_CONFIG=$TEST/cfg/config.json
mkdir -p $TEST/cfg $TEST/etc/firewall

# A local "remote" repository and its clone, which acts as the config repository
git init --bare --initial-branch=main $TEST/remote.git
git init --initial-branch=main $TEST/repo
git -C $TEST/repo remote add origin $TEST/remote.git

echo "rule 1" > $TEST/etc/firewall/rules.conf
```

**2. Start the service in a terminal**

```bash
./baky daemon
```

It stays in the foreground showing the log. Stop it with `Ctrl+C`.

**3. Open the interface in another terminal**

```bash
export TEST=/tmp/baky-test
export BAKY_CONFIG=$TEST/cfg/config.json
./baky
```

The main menu will show the service as inactive: that is expected, because in this test the daemon is not running under systemd. For the same reason, the start and stop keys of *Service → Service status* do not apply here.

**4. Test the config backup**

1. *Config backup → Repository*: `e`, type `/tmp/baky-test/repo`, `enter`.
2. *Config backup → Watched folders*: `a`, type `/tmp/baky-test/etc/firewall`, `enter`, accept the name `firewall` with `enter`.
3. In a third terminal, modify, create and delete files:

   ```bash
   echo "rule 2" >> /tmp/baky-test/etc/firewall/rules.conf
   mkdir /tmp/baky-test/etc/firewall/extra
   echo "nat" > /tmp/baky-test/etc/firewall/extra/nat.conf
   rm /tmp/baky-test/etc/firewall/rules.conf
   ```

4. Expected result, a few seconds after each change:
   - In *Change history* (`r` to refresh): one commit per file, `auto-backup: updated ...` or `auto-backup: deleted ...`.
   - In *Change history*, `enter` on an earlier change shows the differences with the current file, and `r` restores it.
   - In *Service → Live logs*: `Commit created` and `Push succeeded`.
   - In the remote: `git -C /tmp/baky-test/remote.git log --oneline main` shows the same commits.

To test the sync on startup: stop the daemon with `Ctrl+C`, change a file in the watched folder and start it again. The change must be backed up on startup.

**5. Clean up**

```bash
rm -rf /tmp/baky-test
unset TEST BAKY_CONFIG
```

Testing on a real installation (systemd service and remote repository) is in step 7 of [docs/installation.md](docs/installation.md).

## To do

- Encryption of the config repository, so secrets can be backed up too.
- Alerts when the service fails.

## Documentation

- [Installation and setup](docs/installation.md)
- [Config daemon test log](docs/daemon-tests.md)
- [TUI test log](docs/tui-tests.md)

## Authors

- Jose D. Amaya — MAGITI Project Researcher
- Juan M. Florez — MAGITI Project Researcher

Based on an interview with Luis E. Sepúlveda, GRID Systems Administrator (June 22, 2026).

## License

MIT. See [LICENSE](LICENSE).
