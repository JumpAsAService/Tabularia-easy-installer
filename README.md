# tabularia-installer

Installs [Tabularia](https://github.com/JumpAsAService/Tabularia) on your computer: one
program, in a window of your browser or in the terminal.

It creates a small Kubernetes of its own inside Docker (with [kind](https://kind.sigs.k8s.io)),
installs PostgreSQL, Valkey, an S3 storage and Tabularia in it, and gives you the address
and how to sign in. It never touches a cluster it did not create.

## What you need

- Docker, running on this computer: Docker Engine on Linux, Docker Desktop on macOS and
  Windows. The page has the link to download Docker Desktop. In companies with more than 250 employees, or more
  than 10 million dollars of revenue, Docker Desktop has to be paid for. Podman and a Docker on another computer
  are recognised and refused
- 8 GB of memory, 16 for ten or fifteen people. Tabularia uses about 2 GB at rest; the rest is
  for your flows, and what does not fit goes to the disk
- 15 GB of free disk
- a connection to Docker Hub, for about 1.1 GB. On a company network that means `docker.io` and
  `docker.com`, with all their subdomains. Where only Docker gets out, through a proxy or with
  certificates of the company, the images come through it

Nothing else: kind, Helm and the rest are inside the installer. It looks at all this
first, and says what is missing and what to do, before it changes anything.

## In the browser

Open the program with a double click: the page comes up in your browser. From a terminal it is
`tabularia-installer`, or `tabularia-installer ui`. Keep the program open, and the computer on, until the
installation is over; the tab can be closed.

Afterwards both can be closed: Tabularia stays on, at the same address. After a restart of the computer it
comes back with Docker. On Windows and on a Mac, open Docker Desktop first and give it a couple of minutes.

## In the terminal

    tabularia-installer install

On a server you reach with SSH there is no browser to open: `tabularia-installer` alone does the same as
`install`. Put it first where the terminal finds it: `sudo install tabularia-installer /usr/local/bin/`.
Otherwise write `./tabularia-installer`, from the folder it is in.

It asks for your e-mail, a password (or makes one), a port and how much sample data you want.
To install from a script:

    TABULARIA_ADMIN_PASSWORD=… tabularia-installer install --email ada@example.com --yes

| Command | What it does |
|---|---|
| `install` | installs, or completes an installation that was interrupted |
| `ui` | the same, in the browser |
| `add` | connects optional components to an installation that is there |
| `components` | writes an example of the file for `--components` |
| `upgrade` | takes an installation to the version this installer carries; the data stays |
| `check` | looks at this computer, changes nothing |
| `status` | says how the installation is |
| `stop`, `start` | frees the memory and takes it back; the data stays. Stopped, it stays so after a restart of the computer |
| `share`, `unshare` | lets your colleagues in from the company's network, and keeps Tabularia to this computer again |
| `uninstall` | removes the cluster **and all its data**, after asking for its name. Files in an S3 storage of yours stay |

`--plain` writes simple lines, `--json` one event per line, `--lang en|it` chooses the
language, `--name` keeps a second installation apart from the first.

## Let your colleagues in

Tabularia opens on this computer only, until you want otherwise: the switch «Let your colleagues in» in
the page, or

    tabularia-installer share

It gives the address to send them, `http://` and the one of this computer in the network, with the first free
port from 8081 on. Use it yourself too: the links you share begin with it. To close it again, at any time:
`tabularia-installer unshare`. The port stays the same for the next time.

Then, in Tabularia, give them access. A new user sees no folder until you say so:

1. **Administration → Users**: create a user for each of them.
2. **Administration → Groups**: create a group and add them to it.
3. **Explore**, the folder to show (`Sample`, for example), **Folder settings**: under **Permissions** choose
   the group and «view», then **Grant**.

Know that:

- This computer must stay on. On a laptop that is closed, nobody comes in.
- The connection is not encrypted: use it only on the company's network, or through a VPN. On Linux whoever comes
  from a public address is refused, because there Docker opens its ports before the firewall of the computer has
  a say.
- Try it from another computer or a phone. If it does not open, the port has to be allowed in the
  firewall of this computer or of the network.
- The notebooks open on this computer only, from `http://localhost` and the port of the installation.

It is one more small container next to the cluster, `tabularia-network`, with no data in it. It comes back with
Docker, stays when Tabularia is stopped, to say so to whoever comes, and goes away with `uninstall`.

## Sample data

An invented pasta and bakery company, with its order system on PostgreSQL and its CRM on
ClickHouse, and a folder `Sample` in Tabularia with tables, flows, reports and a dashboard.
The page and the form propose the small one, and you can choose none. With `--yes` there is none unless
`--samples` asks for it:

| Size | Orders | CRM contacts | Time | Free disk, on top |
|---|---|---|---|---|
| `small` | 30,000 | 60,000 | about 3 minutes | 1 GB |
| `medium` | 1 million | 2 million | about ten minutes | 4 GB |
| `robust` | 12 million | 60 million | about an hour | 20 GB |
| `massive` | 12 million | 1 billion | a couple of hours | 50 GB |

Tabularia can be used while they arrive, and they keep arriving if you close the installer.
To add them to an installation that has none: «Add the sample data» in the page, or
`tabularia-installer install --samples small`.

## Optional components

Everything works without them. In the page they are under «Advanced options»; in the terminal
the form asks about each one. All but the storage can also be added later: «Add a component» in
the page, or

    tabularia-installer add

| Component | What it is for |
|---|---|
| your own S3 storage | the data goes there instead of the storage made in the cluster. Chosen at the start: once there is data in it, it does not change |
| ClickHouse | one more engine for the flows, besides DuckDB: made here, or a server you have |
| more ClickHouse servers | each is an engine of its own, to keep heavy work apart |
| scripts and statistics | Python and R in the flows, notebooks, statistical models. Tabularia builds their images and needs a registry to keep them: made here, or yours |
| AI | the assistants, with the key of your provider |
| Git | published flows are written to a branch, or come from it |
| images for the Container nodes | a Docker registry of yours, whose images the flows can run, each in its own container |

Each one is really tried, with Tabularia's own code, from inside the cluster: the storage is written and
read, a ClickHouse server must read a file from the storage by itself. A registry of yours for the scripts
must take a push. Without the storage, the engine or that registry the installation stops there, before Tabularia has any data, and lets you change the answers. If one of the others
does not answer, Tabularia works all the same, and the installer says what was not connected and why.

### ClickHouse: made here, or yours

**Made here** there is nothing to fill in: a user that can do only its work, the keys of the storage kept
by the server in a named collection, limits that make a large query spill to disk. It takes about 1 GB of
memory more at rest, and up to a quarter of Docker's memory when it works, shared if there are more.
In a script: `--clickhouse cluster`.

**A server you have** reads the storage by itself, and cannot see one that lives in this computer's
cluster: it needs your own S3 storage too, one that both can reach. The installer asks for both.

ClickHouse is not taken away afterwards: there may be flows that run on it.

### Scripts and statistics: the registry

**Made here** there is nothing to fill in. The registry has a password of its own, only the builds of
Tabularia push to it, and the cluster is told to trust it.

**A registry you have** needs its path (`registry.example.com/tabularia`, or `docker.io/your-name`) and a
user that can push. If its certificate is signed by your company's authority, give that certificate too:
the builds and the cluster will trust it. The registry does not change afterwards: the images are in it.

Either way the installer also makes the storage the scripts exchange files through, apart from the one with
your data. Then, in Tabularia: **Administration → Scripting environments** to build a Python or R
environment, **Administration → Statistical models** to turn on a group of models. The first build
downloads a lot: two or three minutes for Python, eight to twelve for R, which compiles its packages, on a laptop. The notebooks open at `http://notebooks.localhost`, on the same port.

### From a script

    tabularia-installer components > components.yaml      # every question, with an example
    AI_APIKEY=… tabularia-installer install --email ada@example.com --yes --components components.yaml

`${NAME}` in the file is read from the environment, so that no key has to be written in it. The keys of what
was connected afterwards (AI, Git, registry, more servers) are kept by Tabularia, encrypted, and the installer
forgets them.

## If something stops it

Run `install` again, or open the page and press «Go on»: it recognises what is already there
and goes on, with the answers you gave.

- One installer at a time works on an installation: a second one says so and does nothing. If the
  page was closed, `ui` again goes back to it, with the work that is going on.
- The administrator and the port are chosen once. Until the cluster exists the page lets you
  change them; after that the way is a second installation with `--name`, or `uninstall`, which
  deletes the data too.
- If Docker loses the cluster, its data goes with it. The installer says so, and starts again
  from empty, with the same way in, only when asked: a button of its own, or `install --yes`.

## Upgrade

Each version of the installer carries one version of Tabularia. To upgrade, download the new
one: the page offers the upgrade, and in the terminal it is

    tabularia-installer upgrade

1. It downloads the new images while Tabularia goes on working.
2. It saves a copy of the database in the installation's folder, under `backups`, and reads it
   to the end. If the copy fails, nothing has been changed.
3. It upgrades Tabularia, waits until every part of the new version answers, and removes the
   old images.

Projects, flows, connections and data stay where they are. If something stops it, run
`upgrade` again: it goes on from there, and keeps the first copy.

- The copy is of the database: projects, flows, connections, users. It is a PostgreSQL archive,
  for `pg_restore`: [how to put it back](https://github.com/JumpAsAService/Tabularia/blob/main/docs/deploy/upgrading.md#when-something-goes-wrong)
  takes a technical person. The data of the datasources is not in it, and the upgrade does not touch it.
- It never goes back: an older installer refuses a newer installation.
- It upgrades only what it installed.
- `uninstall` removes the copies too.
- Let the flows that are running finish first: the upgrade restarts what runs them.

## Good to know

- Tabularia answers on this computer only (`127.0.0.1`), until you [let your colleagues in](#let-your-colleagues-in).
  In both cases without TLS.
- All your work is in one Docker container, `tabularia-control-plane`, and there is no other copy:
  export what matters. Do not delete it, and do not clean Docker up while Tabularia is stopped:
  `docker container prune` takes it away.
- The passwords and the encryption key are in `keys.json`, which only you can read, in the
  folder that `status` shows.
- Python and R scripts, statistical models, notebooks and the data API are part of Tabularia
  and start switched off. [The guides](https://github.com/JumpAsAService/Tabularia/tree/main/docs)
  say how to turn them on, and how to install Tabularia on a cluster of your own.

## Build it

Go 1.27 or later.

    scripts/chart.sh ../Tabularia 1.5.5      # only to change the version of Tabularia
    go build -o dist/tabularia-installer ./cmd/tabularia-installer
    go test ./...

| Folder | What is in it |
|---|---|
| `engine` | runs steps that depend on each other, together when they can, and tells what happens |
| `install` | the steps: checks, keys, cluster, images, services, Tabularia |
| `cli`, `gui` | the two faces of the same engine |
| `i18n` | every sentence, in English and Italian |

## Licence

[AGPL-3.0](LICENSE), as Tabularia. Contributions from outside need a written agreement first:
open an issue before you write code.
