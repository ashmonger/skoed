# In-Place Upgrade

skoed supports upgrading a running node without losing configuration. The procedure differs slightly depending on how you installed skoed, but in all cases the existing config and data are preserved.

## Debian / Ubuntu (`.deb` package)

```bash
sudo apt install ./skoed_<new-version>_<arch>.deb
```

The package manager replaces the binary. From 0.5.3 on, a `.deb` upgrade restarts skoed on the new binary if the service is enabled. It neither starts nor restarts a disabled service: a stopped one stays stopped, and one started by hand without `enable` keeps running the old binary until it is restarted; run `sudo systemctl enable --now skoed` or `sudo systemctl restart skoed` to run the new binary. Your `/etc/skoed/config.yaml` is never touched by the package — it is preserved across upgrades.

Up to 0.5.2, the package stops and disables the service on every upgrade: the node is down at once, and the service does not start again after a reboot. The upgrade from 0.5.2 or an earlier version, including the upgrade to 0.5.3, still runs the old package's removal script, so run `sudo systemctl enable --now skoed` right after it.

Verify the upgrade:

```bash
skoed version
systemctl status skoed
```

## Docker / Docker Compose

**Docker Compose:**

```bash
docker pull ghcr.io/ashmonger/skoed:<new-tag>
docker compose up -d
```

Compose replaces the running container with one based on the new image. Volumes (your data directory and config file) are preserved.

**Plain Docker:**

```bash
docker stop skoed
docker rm skoed
docker run -d \
  --name skoed \
  -v /etc/skoed:/etc/skoed:ro \
  -v /var/lib/skoed:/var/lib/skoed \
  -p 53:53/udp -p 8080:8080 \
  ghcr.io/ashmonger/skoed:<new-tag>
```

## Binary (tarball)

1. Stop the service:

   ```bash
   sudo systemctl stop skoed
   ```

2. Replace the binary:

   ```bash
   sudo cp skoed /usr/bin/skoed
   sudo chmod 755 /usr/bin/skoed
   ```

3. Start the service:

   ```bash
   sudo systemctl start skoed
   ```

Config at `/etc/skoed/config.yaml` and data at `/var/lib/skoed/` are untouched.

## Cluster rolling upgrade

Upgrade one node at a time to keep the cluster serving DNS throughout. Always upgrade **followers first**, then the **leader last**.

**Recommended order:**

1. Identify the current leader:

   ```bash
   skoed status --api http://<any-node>:8080
   ```

2. Upgrade each follower node using the appropriate method above. Wait for the node to rejoin and reach `follower` state before proceeding to the next one. On a `.deb` node upgraded from 0.5.2 or an earlier version, run `sudo systemctl enable --now skoed` right after its upgrade, before waiting for it to rejoin.

3. Upgrade the leader node last, the same way. Before the leader binary restarts, it transfers leadership to a healthy follower. The transfer takes less than one second. DNS queries are handled by the new leader immediately.

**Expected downtime per node:** less than 1 second during leader transfer. Followers experience zero downtime, except a `.deb` follower upgraded from 0.5.2 or an earlier version: it is down until `systemctl enable --now skoed`, while the cluster keeps serving DNS through the other nodes.

## Downgrade

Downgrading to an earlier release within the **same major version** is supported:

1. Stop skoed.
2. Restore the previous binary.
3. Start skoed.

Before downgrading across minor versions, check the `CHANGELOG` for database schema changes. If a schema migration was applied by the newer version, the older binary may refuse to start or silently misread data. When in doubt, restore from a backup taken before the upgrade rather than rolling back the binary alone.

## Upgrade availability banner

The skoed web UI displays a banner when a newer release is available. skoed checks the GitHub Releases API periodically and compares the latest published tag against the running version. The check is read-only and outbound — no data is sent. The banner links directly to the release notes for the newer version.

To disable the check, set `update_check: false` in `config.yaml` (under `node`).
