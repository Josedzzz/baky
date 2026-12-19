# Installation and setup

This guide gets baky running on a Linux server with systemd: the binary, the service that runs the automatic backups, and the config repository.

## 1. Requirements

| Requirement | What for |
|---|---|
| Go 1.24 or later | Building baky (only on the machine where it is built) |
| `git` | Config backup |
| `systemd` | Running the service in the background |
| SSH key with access to the config repository | Pushing the commits to the remote without a password |

## 2. Build and install the binary

```bash
git clone https://github.com/Josedzzz/baky.git
cd baky
go build -o baky ./cmd
sudo install -m 0755 baky /usr/local/bin/baky
```

## 3. Choose the user

The interface and the service must run as **the same user**, because they share the files in `~/.config/baky/`. That user must be able to:

- read the configuration folders that will be watched,
- `git push` to the config repository with their SSH key.

In the following steps that user is called `grid`; replace it with the real one.

## 4. Clone the config repository

Configurations are stored in a dedicated repository that holds no code. At GRID it is `grid-config-data`:

```bash
git clone git@github.com:MiguelFVasquez/grid-config-data.git ~/grid-config-data
```

Use the SSH address (`git@github.com:...`), not the HTTPS one: the service cannot type a password.

Check that the user can push without being asked for anything:

```bash
ssh -T git@github.com
```

If the user has no name or email configured in Git, baky signs the commits as `baky@<hostname>`.

## 5. Install the service

```bash
sed 's/CHANGE_USER/grid/' deploy/baky.service | sudo tee /etc/systemd/system/baky.service > /dev/null
sudo systemctl daemon-reload
sudo systemctl enable --now baky.service
systemctl status baky.service
```

So that the interface can start, stop and restart the service without asking for a password:

```bash
sed 's/CHANGE_USER/grid/' deploy/baky.sudoers | sudo tee /etc/sudoers.d/baky > /dev/null
sudo chmod 0440 /etc/sudoers.d/baky
sudo visudo -cf /etc/sudoers.d/baky
```

Checking the status does not need `sudo`.

## 6. Configure from the interface

Run `baky` as the chosen user:

1. **Config backup → Repository**: `e`, type the path of the clone (`/home/grid/grid-config-data`) and confirm. `t` checks that it is a valid repository.
2. **Config backup → Watched folders**: `a`, type the folder to watch (`/etc/openvpn`) and then the name it will have inside the repository (`vpn`).

The service applies every change by itself. **Service → Live logs** shows what it is doing.

### Validate the configurations (optional)

In **Watched folders**, `c` on a folder sets the command that validates it and the one that applies it. For a Shorewall firewall:

| Step | Command |
|---|---|
| Validation | `sudo -n shorewall check {dir}` |
| Apply | `sudo -n shorewall try {dir}` |

The apply command is only used when restore is turned on (see below).

The service user must be able to run the validation command with `sudo` without a password. With restore off, which is the default, the validation always runs on the watched folder itself, so the sudo rule can name the exact commands:

```
grid ALL=(root) NOPASSWD: /usr/sbin/shorewall check /etc/shorewall, /usr/sbin/shorewall6 check /etc/shorewall6
```

Do not use a wildcard such as `shorewall check *`. Shorewall runs the `params` file and the extension scripts of the folder it checks as root, so letting the user check a folder of their choice is the same as letting them run any command as root.

### Restoring from the history (optional)

By default baky only backs up: the history shows every version and how it differs from the current file, but baky does not write it back. To put an earlier version back, press `e` on it to export it to `~/.config/baky/exports/<commit>/<folder>/<file>`, and deploy it with the tool that manages the machine. That keeps a single way of changing the machine. In the MAGITI lab that tool is `./magiti desplegar perimetro`, and baky must not be a second one (risk RL16).

To let baky restore, set `"restore": true` in `config.json`. The interface does not offer it on purpose. A restore then validates the version on a temporary copy, runs the apply command on that copy and only then writes the file. Before anything runs, baky checks that it will be able to write the file, so a version is not put into service when it cannot be installed. If the write still fails after the apply command ran, the interface says the restore is incomplete: the running configuration no longer matches the file.

`shorewall try {dir}` without a timeout only goes back to the previous configuration when the new one fails to start. A configuration that starts but locks you out stays in place: restoring through baky has no protection against that.

To restore a file into a root-owned folder such as `/etc/shorewall`, baky also needs to write there as root. It does this only through `baky-install`, a small root-owned helper. The helper writes only inside the folders listed in `/etc/baky/restore-dirs`, keeps the file's owner and mode, and refuses symbolic links and `..` paths. Install it and list the folders that may be restored:

```bash
sudo install -o root -g root -m 0755 deploy/baky-install /usr/local/sbin/baky-install
sudo install -d -o root -g root -m 0755 /etc/baky
echo /etc/shorewall | sudo tee /etc/baky/restore-dirs > /dev/null
```

`/etc/baky/restore-dirs` takes one absolute folder per line, and must stay owned by root and writable only by root. The helper checks both before writing anything. The helper uses GNU `stat` and `realpath`, which every usual Linux distribution has.

A restore validates and applies a temporary copy, whose name changes every time, so the sudo rule needs wildcards:

```
grid ALL=(root) NOPASSWD: /usr/sbin/shorewall check *, /usr/sbin/shorewall try *, /usr/local/sbin/baky-install
```

Do not grant `/usr/bin/install`, `cp`, `tee` or similar commands instead: with any arguments they let the user overwrite any file on the system as root.

With this rule the service user is, in practice, root: it can validate or apply a folder it prepared (see above), and `baky-install` can write the scripts that Shorewall runs as root when it starts. Whoever controls the service user, or can edit baky's configuration, controls the machine. Use a dedicated account for baky, protect it like an administrator account, and keep restore off where another tool deploys the configuration.

### Keep secrets out of the repository

baky never backs up the usual names of keys and secrets (`*.key`, `*.pem`, `pki/`, `private/` and others), or any file that holds a private key. Check that list against what the watched folders hold, and add what is missing with `x` in **Watched folders**: database passwords, API tokens, or files with an unusual name. For example, for `/etc/openvpn` with a password file for the management interface:

```
*.pass, auth/
```

After adding a folder, look at the log: every file left out for holding a private key shows up as `Not backed up, it holds a private key`. Then check on the remote that nothing secret got through.

Excluded files are not backed up by baky at all, so make sure the VM backups of XCP-ng cover them.

A file that was backed up before it was excluded stays in the history and on the remote. Change that secret, and rewrite the history if it must disappear.

## 7. Check that it works

```bash
echo "# test" | sudo tee -a /etc/openvpn/test.conf
```

Within a few seconds, **Config backup → Change history** should show a commit `auto-backup: updated test.conf (...)`, and the log should show the lines `Commit created` and `Push succeeded`.

## Upgrading from a version with file backups

baky no longer makes `tar.gz` backups. `baky backup` and `baky restore` are gone, and the service stops the scheduled backups as soon as it is updated. Existing archives stay where they are and can be read with `tar -xzf`.

The old paths and destination are ignored, and dropped from `config.json` on the next change. `state.json` is no longer used and can be deleted.

## Migrating from magiti-config-backup

If the machine had the Bash daemon (`magiti-backup.service`):

```bash
# 1. Stop and disable the old service
sudo systemctl disable --now magiti-backup.service

# 2. Import the folders it was watching
baky import-magiti ~/proyectos/magiti-config-backup/scripts/config.json

# 3. Set the new repository from the interface (step 6.1) and install the service (step 5)
```

The old repository is not imported: it mixed the daemon's code with the backups. The configurations move to the dedicated repository, and on its first start the service backs them all up.

After checking that baky works, the unit `/etc/systemd/system/magiti-backup.service` and the rule `/etc/sudoers.d/magiti-backup` can be removed.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| The log shows `Push failed` | The service user has no SSH access to the remote, or the clone uses an HTTPS address. The commits are kept and the push is retried. |
| `Config backup disabled: ... is not a valid Git repository` | The configured path is not a Git clone. Fix it in *Repository*. |
| A change shows up as `[validation failed]` | The saved configuration does not pass the validation command. The log and the commit include the error. If the error comes from `sudo`, the passwordless permission is missing. |
| `Watched folder not accessible, skipping` | The folder does not exist or the service user cannot read it. What was already backed up is kept. |
| The interface shows the service as inactive | `systemctl status baky.service` and `journalctl -u baky.service` show the reason. |
| Starting or stopping from the interface fails | The sudoers rule from step 5 is missing. |
| The interface does not show what the service is doing | The interface and the service run as different users and use different files. |
