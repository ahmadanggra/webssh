# WebSSH internal build (`webssh:internal`)

How to build and run our own WebSSH image from the `log_terminal_output`
branch, which adds **per-host terminal output logs** on top of upstream
WebSSH (<https://github.com/bifrost0x/webssh>).

The image is only on the machine where it was built. It is not published to
any registry, so every machine either builds it or receives a copy
(see [Use it on another machine](#use-it-on-another-machine)).

## Prerequisites

- Docker with Compose v2 (`docker compose version`)
- Git
- About 2 GB of free disk space for the build
- Go and Node are **not** needed: the Dockerfile builds everything inside
  containers

## 1. Get the code

On a machine that already has the repository:

```bash
cd ~/webssh
git checkout log_terminal_output
git pull            # only if the branch is pushed to a remote
```

On a new machine, clone it first (from your fork or Gitea, or see
[Use it on another machine](#use-it-on-another-machine) for moving the branch
without a remote).

## 2. Build the image

From the repository root:

```bash
docker build -t webssh:internal .
```

The first build takes a few minutes; later builds reuse the cache. Check it:

```bash
docker images webssh:internal
```

For troubleshooting there is a variant with a BusyBox shell inside:

```bash
docker build --target debug -t webssh:internal-debug .
```

## 3. Configure Compose

Put this in `docker-compose.override.yml` next to `docker-compose.yml`
(merge it with what is already there):

```yaml
services:
  webssh:
    # Our build instead of ghcr.io/bifrost0x/webssh:latest.
    image: webssh:internal
    environment:
      # Directory inside the container for the terminal output logs.
      - TERMINAL_LOG_DIR=/app/terminal_logs
      # Optional: log file names use this time zone (default UTC).
      # - TZ=Asia/Jakarta
    volumes:
      - ./terminal_logs:/app/terminal_logs
```

Create the log folder and hand it to the container user (uid 1000):

```bash
mkdir -p terminal_logs
sudo chown 1000:1000 terminal_logs
```

## 4. Start it

```bash
docker compose up -d webssh
docker ps --filter name='^webssh$' --format '{{.Image}}  {{.Status}}'
```

Expected: `webssh:internal  Up … (healthy)`.

## 5. Check the feature

1. Sign in to WebSSH.
2. Hosts → click a host → **Edit** → **Advanced Settings** → tick
   **Log terminal output to a file** → **Save**.
   If the box is greyed out, `TERMINAL_LOG_DIR` is not set: check step 3.
3. Connect to the host. The first terminal line says
   `[webssh] Logging output to <host>_<YYYYMMDD-HHMMSS>.log`.
4. Run a few commands, close the tab, then look at the file:

   ```bash
   ls -l terminal_logs/
   cat terminal_logs/<host>_*.log
   ```

The log is plain text (no colour codes, pager prompts like `--More--`
removed), one file per connection, mode `0600`. Nothing is ever deleted
automatically: clean up old logs yourself.

## Network devices

The `network_cmd_automation` branch also runs **Automation** and **Command
Sets** on routers and switches. Build the image from that branch to get it
(step 1, `git checkout network_cmd_automation`). How it works is in
[docs/wiki/Automation.md](docs/wiki/Automation.md#network-devices).

| Device | Version | Terminal | Automation and command sets |
|---|---|---|---|
| Cisco IOS XE (C8000v) | 17.16.01a | Tested | Tested |
| Cisco IOL switch | 17.12.01 | Tested | Tested |
| Cisco NX-OS (Nexus 9300v) | 10.5.2.F | Tested | Tested |
| Cisco IOS XR (XRd control plane) | 25.2.1 | Tested | Tested |
| Arista cEOS | 4.34.4M | Tested | Tested |
| Others (Juniper Junos, MikroTik RouterOS, Aruba, Ubiquiti, …) | | Mostly works | Not tested, may not be supported |

All tested devices ran in containerlab.

Notes:

- Set the host's **Role** to **Network** unless WebSSH detects it as Cisco.
- Automation runs `show` commands only.
- For a command set joined by new line, put `terminal length 0` (or the
  device's equivalent) first. Otherwise a `--More--` page eats the first
  character of the next command.
- MikroTik RouterOS 6.48.6 drops the connection when WebSSH checks for SFTP
  (give the login user the `ftp` policy) and 30 seconds later on WebSSH's
  keepalive. See [ROADMAP.md](ROADMAP.md).

## Rebuild after changes

```bash
git pull                          # or commit your local changes
docker build -t webssh:internal .
docker compose up -d webssh       # recreates the container with the new image
docker image prune -f             # optional: drop the old, now untagged image
```

Data in the `webssh_data` volume and the logs in `terminal_logs/` are kept.

## Use it on another machine

### Copy the built image (same CPU type only)

Works when both machines are x86_64/amd64 (or both ARM):

```bash
# on the build machine
docker save webssh:internal | gzip > webssh-internal.tar.gz
scp webssh-internal.tar.gz user@other-machine:~

# on the other machine
gunzip -c webssh-internal.tar.gz | docker load
```

Then do steps 3 and 4 on that machine.

### Build it there (any CPU type)

Move the branch with a Git bundle when it is not pushed anywhere:

```bash
# on this machine
git bundle create webssh-internal.bundle main..log_terminal_output

# on the other machine, inside a clone of the upstream repository
git fetch /path/to/webssh-internal.bundle log_terminal_output:log_terminal_output
git checkout log_terminal_output
docker build -t webssh:internal .
```

Then do steps 3 and 4.

## Go back to the official image

Remove the `image: webssh:internal` line from `docker-compose.override.yml`,
then:

```bash
docker compose pull webssh
docker compose up -d webssh
```

The official image ignores the log option: hosts keep the setting, nothing is
logged.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| Checkbox greyed out with "TERMINAL_LOG_DIR is not set" | The variable is missing from the `webssh` service: check `docker compose config` and restart |
| Terminal says "Terminal output log unavailable" | The folder is not writable by uid 1000: `sudo chown 1000:1000 terminal_logs`. `docker logs webssh` shows the exact error |
| Container does not start, log mentions `TERMINAL_LOG_DIR` | The path must be absolute, e.g. `/app/terminal_logs` |
| File names are in UTC | Set `TZ` in the `webssh` environment |
| `docker load` image will not run | The machines have different CPU types: build on the target machine instead |
