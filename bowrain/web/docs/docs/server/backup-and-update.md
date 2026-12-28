---
title: Back up and update your server
sidebar_label: Back up and update
sidebar_position: 3
description: Back up a Bowrain server you run, restore it, update it to a new release, and what to do when an update has to be taken back.
---

# Back up and update your server

This page is for a server set up as in
[Set up a server for production](/server/self-hosting). Run the commands in the
folder that has your `compose.yaml`.

## What to back up {#what-to-back-up}

| What | Without it |
| --- | --- |
| The database, in the volume `postgres-data` | You lose everything: the content, the context, the people and their decisions |
| The file storage, in the volume `blob-data` or your S3 bucket | The pictures, video and sound of your files are gone. The database has only their names |
| `.env` and `compose.override.yaml` | You lose the secrets key, and nobody can read the [stored connector secrets and AI keys](/server/self-hosting#secrets-key) |

Keep the copy of `.env` apart from the backups, because its key opens the secrets
in them. Your identity provider has data of its own. Back it up as its own guide
describes.

## Back up {#backup}

Save this as `backup.sh` in the same folder, and make it executable. If your
folder is not `/opt/bowrain`, change it here and below:

```bash
#!/bin/sh
set -e
cd /opt/bowrain
mkdir -p /opt/backups
day=$(date +%Y%m%d-%H%M)
docker compose exec -T postgres pg_dump -U bowrain -Fc bowrain > /opt/backups/bowrain-$day.dump
docker compose exec -T bowrain-server tar -C /data -cf - blobs > /opt/backups/bowrain-files-$day.tar
```

Keep the order. A file is stored before the database refers to it, so files
copied after the database are complete.

With an [S3 bucket](/server/self-hosting#persistent-storage), leave the last line
out, and back up the bucket with your storage provider's own tools.

<span id="scheduled-backups"></span>To run it every night at two, add it to cron:

```bash
0 2 * * * /opt/bowrain/backup.sh
```

Copy the backups to another machine. Restore one there once, before you need it.

## Restore {#restore}

:::danger
This deletes the database that is there now.
:::

1. Stop the server and the worker:

   ```bash
   docker compose stop bowrain-server bowrain-worker
   ```

   On a new machine, put `compose.yaml`, `traefik.yml`, `.env` and
   `compose.override.yaml` in place, and start only the database:
   `docker compose up -d --wait postgres`.

2. Put the backup into an empty database. Over an existing one, the restore
   fails halfway:

   ```bash
   docker compose exec -T postgres dropdb -U bowrain --force bowrain
   docker compose exec -T postgres createdb -U bowrain bowrain
   docker compose exec -T postgres pg_restore -U bowrain -d bowrain --exit-on-error < /opt/backups/bowrain-20261226-0200.dump
   ```

   If the last command stops with an error, the database is not complete. Start
   this step again.

3. Put the files back. With an S3 bucket, restore the bucket instead:

   ```bash
   docker compose run --rm -T --no-deps --entrypoint tar bowrain-server -C /data -xf - < /opt/backups/bowrain-files-20261226-0200.tar
   ```

4. Start everything, and open a document with a picture in it:

   ```bash
   docker compose up -d
   ```

## Update {#updating}

The new version changes the database when it first starts. After that, an older
version [can't use it](#running-an-older-version).

1. Read what changes in the
   [release notes](https://github.com/neokapi/neokapi/releases), and whether you
   need a new `compose.yaml`.
2. [Back up](#backup).
3. Set `BOWRAIN_VERSION` in `.env` to the new release. It sets the version of the
   server, the worker and the web app, which must be the same.
4. Get the images and start them:

   ```bash
   docker compose pull
   docker compose up -d
   ```

5. Open `/api/v1/health` on your server, and check the version.

### After 1.5.1: set the plan of your workspaces {#workspace-plan}

In a release after 1.5.1, only the owner of a workspace on Free can change the voice and the
terms. The current `compose.yaml` puts every workspace on Enterprise, without limits. If you
keep an older `compose.yaml`, a workspace is on Free after its trial. To avoid that, add
this to the `environment` of `bowrain-server`:

```yaml
BOWRAIN_WORKSPACE_PLAN: enterprise
```

The workspaces move to the plan when the server starts.

## Go back to an older version {#running-an-older-version}

The server and the worker don't start on a database that a newer release has
changed. The log has a line with this text, and the versions of both:

```text
the database was migrated by a newer release
```

You have two ways out:

- **Go forward.** Set `BOWRAIN_VERSION` to the newer release again, or to a later
  one that fixes your problem.
- **Go back.** Set `BOWRAIN_VERSION` to the older release, and
  [restore](#restore) the backup from before the update. **Everything people did
  since that backup is lost.**

`bowrain-server --migrate-only` updates the database and stops. On a database that
a newer release has changed, it changes nothing and fails with the same text.

## Image versions {#docker-image-tags}

The images are `bowrain-server`, `bowrain-worker` and `bowrain-web`, under
`ghcr.io/neokapi/`.

| `BOWRAIN_VERSION` | What you get |
| --- | --- |
| A release, such as `1.5.0` | That release. It never changes, so you decide when to update |
| `latest` | The last release, built again each week with security fixes in the images it is based on |
| `main` | The latest build of the main branch, several times a day |

Check before you move from `main` to `latest`: the last release can be older than
the build you ran, and then it doesn't start. Until 2026-11-24, `latest` followed
the main branch. If you ran it then, you can move to 1.5.0, which includes
everything those builds changed.

To get the images, sign in with `docker login ghcr.io`, with an account that can
read them. Without one,
[build the binaries](/server/overview#building-the-binaries).
