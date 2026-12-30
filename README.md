# tabularia-installer

Puts [Tabularia](https://github.com/JumpAsAService/Tabularia) on your computer, to try it yourself, or on a
server, to try it with your colleagues. It is one program: open it, and a page in your browser does the rest
with you.

## What computer do you have?

| | Download | Then |
|---|---|---|
| **Windows** 10 or 11 | `tabularia-installer-windows.exe` | open it with a double click |
| **Mac**, Apple or Intel | `tabularia-installer-mac.zip` | open it, then open the file that comes out |
| **Linux** | `tabularia-installer-linux-amd64.tar.gz` | [follow these steps](#on-a-linux-server) |

**[The files are here][files].** The computer needs 20 GB of free disk and 16 GB of memory. With 8 of memory it
works, but large files are slow.

### The first time, Windows stops you

It says «Windows protected your PC», because it does not know this program yet.

1. If the browser holds the file back, open the menu next to it and choose **Keep**.
2. Open the file. On the blue window press **More info**, then **Run anyway**.

If there is no «Run anyway», this computer opens only the programs it knows: ask your IT.

### The first time, the Mac stops you

It says that it cannot verify `tabularia-installer.command`.

1. Press **Done**, not «Move to Trash».
2. Open the Apple menu, **System Settings**, **Privacy & Security**, and go down to **Security**.
3. Press **Open Anyway** and give the password of the Mac. The button is there for about an hour: if you do
   not see it, open the file again first.

### What happens then

1. A window with a few lines opens, and the page in your browser. Leave the window open until the installation
   is over. The page can be closed.
2. Tabularia works inside another program, Docker. If something is missing, the page [lists it](#what-it-may-have-to-install)
   and installs it only after you accept; or it tells you how to do it yourself. It goes on by itself as soon as Docker
   is ready.
3. The page asks for your e-mail, a password and whether you want sample data. Say yes: they come with a guided
   tour.
4. Press **Install**. It usually takes about ten minutes, almost all of them to download 1.4 GB. If Docker is not
   there yet, keep an hour free.

At the end there are the address, how to sign in, and the button **Open Tabularia**.

### What it may have to install

Only what is missing, and only if you accept. On Windows and on a Mac you follow the windows of Docker's own
installation, and Docker asks you to accept its terms the first time you open it: the installer never does it for you.

| | What | On which terms |
|---|---|---|
| **Windows** 10 22H2, 11 23H2 or later, 8 GB of memory | Docker Desktop, 600 MB, and WSL 2, a part of Windows. If WSL was not there, restart the computer when the installer says so, then open it again: it goes on from where it was | [Docker's][terms] |
| **Mac**, one of the last three versions of macOS, 4 GB of memory | Docker Desktop, 600 MB | [Docker's][terms] |
| **Linux**: Debian, Ubuntu, Fedora, openSUSE, Arch and those made from Debian, Ubuntu or Arch | Docker Engine, from the packages of the distribution. Your user is let use it, which gives the same powers as an administrator | [Apache 2.0](https://www.apache.org/licenses/LICENSE-2.0) |

Docker Desktop is free for personal use, for schools, for non-commercial open source projects and for companies with
fewer than 250 employees and less than 10 million dollars of revenue. The others, and public bodies, have to pay.

## Let your colleagues try it

From your own computer it is a switch: **Let your colleagues in**, on the page of the installer. It gives you
the address to send them, and works as long as your computer is on, awake and on the company's network. For more
than an afternoon a server is better.

### On a Linux server

You need Ubuntu 22.04, Debian 11, Red Hat 9 or later, on a computer or a virtual machine, with 16 GB of memory for
ten or fifteen people and 20 GB of free disk. If you have a Windows Server, make a Linux virtual machine: Docker
Desktop does not run on Windows Server.

1. On Red Hat and those made from it, install Docker Engine as [Docker explains](https://docs.docker.com/engine/install/).
   Then have it start with the server, let your user use it, and sign out and in again:

       sudo systemctl enable --now docker
       sudo usermod -aG docker $USER

   On Debian, Ubuntu and Fedora the installer does all this, at step 3.

2. Copy the [file for Linux][files] to the server, and there:

       tar -xzf tabularia-installer-linux-amd64.tar.gz
       sudo install tabularia-installer /usr/local/bin/

   If the server has an ARM processor, the file is `tabularia-installer-linux-arm64.tar.gz`.

3. Install Tabularia. It asks for your e-mail, a password, a port and the sample data:

       tabularia-installer install

   If Docker is missing, it first shows what it would install, with the exact command, and asks. Then sign out and in
   again, and write the same command. If the connection to the server falls, write it again too: it goes on from where
   it was.

4. Let your colleagues in. It gives you the address to send them, with the first free port from 8081 on:

       tabularia-installer share

   To share a link, open Tabularia from there too: then it works for them as well. `tabularia-installer unshare`
   closes it again.

### Give them access

A new user of Tabularia has a folder of their own to work in, and sees none of the others until you say so.

1. **Administration → Admin → Users**: create a user for each of them.
2. **Administration → Admin → Groups**: create a group, press its name and add them to it.
3. **Explore**, the folder to show (for example `Sample`), then the last button at the top right, the folder's
   settings: under **Permissions** choose the group and «view», then **Grant**.

Try the address from another computer or from a phone. If it does not open, its port has to be allowed in the
firewall. Use it only on the company's network or through a VPN: on Linux, whoever comes from a public address is
refused.

### Encrypt the connection

At the start the connection is not encrypted: somebody in the network could read the passwords and the data that pass.
That is fine to try the sample data. For confidential data choose one of these, in the page under **Encrypted
connection (https)** or on a server:

- **With the company's certificate.** Your colleagues see no warning. Ask your IT for three things: a certificate for a
  name such as `tabularia.example.com`, its key without a password, both in PEM format, and that name leading to this
  computer in the company's DNS. Then:

      tabularia-installer share --certificate tabularia.crt --key tabularia.key

  If the certificate is good for more than one name, add `--address tabularia.example.com`. When it is about to end,
  give the new one in the same way; if its key is the same, the certificate alone will do.
- **With a certificate made here.** Nothing to ask for, but the browsers do not know it: the first time, and now and
  then after that, each colleague is warned and has to choose to go on. Some companies do not allow it.

      tabularia-installer share --https on

The port stays the same, and whoever uses the old `http://` address is sent to the encrypted one. With the company's
certificate send your colleagues the new address: from the old one, with the numbers, their browser warns them.
`--https off` goes back. Then too the address is another; if it does not open for somebody, they have to clear their
browser's cache, which remembers the encrypted one.

## Tomorrow

- Tabularia stays on when you close the page and the program. Save its `http://localhost` address among your
  favourites: on that computer it never changes.
- After a restart of the computer, on Windows and on a Mac open Docker Desktop and give it a couple of minutes. On
  Linux it comes back with Docker.
- Open the installer again to see your password, or to stop Tabularia and free its memory. It recognises what is
  there. On a server the commands are `status`, `stop` and `start`.
- **All your work is in one place**, a container of Docker called `tabularia-control-plane`. Do not delete it, do not
  clean Docker up while Tabularia is stopped, and [save a copy](#save-a-copy) now and then.

## Save a copy

Open the installer and press **Save a copy**. Tables, flows, reports, users and settings go into one file, in the
folder `Tabularia-copies` of your own folder, while everybody goes on working. On a server:

    tabularia-installer save

- **Put the file somewhere else**: on another disk, or in a folder of the company. If the computer breaks, the copy in
  it breaks too.
- The file has your data and the passwords in it. Whoever has it can read them.
- The charts of **Administration → Monitoring** are not in it: they start again from that day.

To start again from a copy, on this computer or on another one, also with another system: open the installer and
choose **Do you have a copy already? Start from it**, below **Install**. On a server:

    tabularia-installer install --from tabularia-2026-12-27-1030.tabularia

You sign in as you did when the copy was made. A copy never takes the place of a Tabularia that is there: save that
one if you need it, uninstall it, then start from the copy. If your colleagues came in, let them in again.

## If something goes wrong

| What you see | What to do |
|---|---|
| The installation has stopped | Press **Try again** or **Go on**. If the page is closed, open the program again. What was done is kept |
| Docker is not running | Open Docker Desktop: the page goes on by itself |
| Tabularia does not open | Open Docker Desktop and wait a couple of minutes. Then open the installer: it says how Tabularia is, and what to press |
| You forgot the password | Open the installer. On a server, `tabularia-installer status` says which file it is in. If you changed it in Tabularia, only you know the new one |
| A download stops, on the company's network | Ask your IT to allow `docker.io` and `docker.com`, with all their subdomains |
| The browser says that the connection is not private | The certificate was made here, and the browser does not know it: choose **Advanced**, then go on. With the company's certificate it does not happen |
| Your colleagues cannot come in | The computer must be on and awake, on the same network, with the port allowed in the firewall. In another network its address is another: open the installer and send them the new one |
| Tabularia is no longer in Docker | Its container was deleted, with the work in it. The page lets you start again from a copy you saved, or from empty |

If it is not enough, the page has **Details**, with a button to copy them for your IT. Or
[open an issue on GitHub](https://github.com/JumpAsAService/Tabularia/issues/new/choose): it takes an account, and
everybody can read it, so leave out passwords and data. The installer sends nothing by itself.

## Upgrade

Each installer brings one version of Tabularia. Download [the new one][files] and open it: the page offers the
upgrade. On a server, put it in the place of the old one as in step 2, then:

    tabularia-installer upgrade

Projects, flows, connections and data stay where they are. It is better when nobody is at work: for a few minutes
Tabularia may not answer, and the flows that are running are interrupted.

## Remove

Open the installer and press **Uninstall**, at the bottom of the page. On a server:

    tabularia-installer uninstall

It asks for the name of the installation, because **it deletes all that you and your colleagues have done**, the sample
data too. If you may need it again, save a copy first: the files in `Tabularia-copies` stay. Then throw away the program
too. Docker stays: remove it as any other program, if you do not need it. On Windows the space comes back to Docker, and
not always to the disk: Docker Desktop keeps its own file as large as it has been.

---

The rest is for whoever looks after computers.

## In the terminal

Without a command it opens the page, or asks its questions in the terminal where there is no browser, as through
SSH. To install from a script:

    TABULARIA_ADMIN_PASSWORD=… tabularia-installer install --email ada@example.com --yes

`--yes` does not accept what is not ours: where Docker is missing the command says what it would install and stops.
`--accept-needs` accepts that too. It uses `sudo`, which must not need a password if nobody is there to give it.

| Command | What it does |
|---|---|
| `install` | installs, or goes on from where it stopped |
| `ui` | the same, in the browser |
| `check` | looks at this computer, changes nothing |
| `save` | saves a copy of everything in a file. `--file` says where |
| `install --from` | installs from a copy. The answers are in it: only `--port` and `--name` can be added |
| `status` | says how the installation is |
| `stop`, `start` | frees the memory and takes it back. Stopped, it stays so after a restart of the computer |
| `share`, `unshare` | lets your colleagues in, and keeps them out again. `--https on` or `--certificate` encrypts their connection |
| `add` | connects optional components to an installation that is there |
| `components` | writes an example of the file for `--components` |
| `upgrade` | takes an installation to the version this installer carries |
| `uninstall` | removes the installation and its data. Files in an S3 storage of yours stay |
| `licenses` | prints the licence of the installer, and those of the software it contains |

`--plain` writes simple lines, `--json` one event per line, `--lang en|it` chooses the language, `--name` keeps a
second installation apart from the first.

## What it does

It creates a small Kubernetes of its own inside Docker, with [kind](https://kind.sigs.k8s.io), and installs
PostgreSQL, Valkey, an S3 storage and Tabularia in it. kind and Helm are inside the program. It never touches a
cluster it did not create. Podman, and a Docker on another computer, are recognised and refused.

- The images come from Docker Hub: 1.1 GB, and 0.3 for the sample data. Where only Docker gets out, through a proxy
  or with certificates of the company, they come through it. Only what measures the memory and the processor of each
  part, for the pages **Cluster** and **Monitoring** of **Administration**, comes from `registry.k8s.io`: where that is
  closed they go without those figures, and the rest works.
- Tabularia uses about 2 GB of memory at rest. Its workers share three quarters of what Docker has, and what does not
  fit goes to the disk. How many workers there are, and the memory of each, change from **Administration → Workers**.
- It answers on `127.0.0.1` only, in clear. `share` adds a container next to the cluster, `tabularia-network`, with
  no data in it. It comes back with Docker, stays when Tabularia is stopped, to say so to whoever comes, and goes
  away with `uninstall`. The port stays the same for the next time.
- On Linux Docker opens its ports before the firewall of the computer has a say: this is why `tabularia-network`
  refuses public addresses. With Docker Desktop it cannot tell them apart.
- With https, `tabularia-network` ends the encryption: from there to the cluster the way is all inside this computer.
  The certificate and its key are in `https.json`, which only you can read, and in a volume of that container, not in
  what `docker inspect` shows. One made here is good for 800 days, signs nothing else, and is made again when the
  colleagues are let in from another address.
- The passwords and the encryption key are in `keys.json`, which only you can read, in the folder that `status` shows.
- The page of the installer is for you alone: its address has a key, and the browser gets it from a file that only you
  can read. On Linux you may see the folder of that file, `Tabularia-page-…`, for a moment in your own.
- The administrator and the port are chosen once. To change them, make a second installation with `--name`.
- After a restart, or a start from a copy, the additional ClickHouse servers may take a minute more to answer.
- `docker container prune` deletes a Tabularia that is stopped. If Docker loses the container, the installer starts
  again from empty only when asked: a button of its own, or `install --yes`.
- What was on the computer before stays as it was: the other containers, images, volumes and clusters of Docker, your
  `~/.kube/config`, and Docker itself. Uninstalling takes away only what the installer made, and the images it downloaded
  into this computer's Docker, unless they were there already. What else you put in its folder stays there. A cluster
  of somebody else with the same name stops it.
- To be sure that a file is ours, compare it with `SHA256SUMS`, which is with the others: `sha256sum` on Linux,
  `shasum -a 256` on a Mac, `Get-FileHash` in PowerShell.

The upgrade downloads the new images while Tabularia works, then saves a copy of the database in the installation's
folder, under `backups`, and reads it to the end. Only then does it move to the new version. If something stops it, run
`upgrade` again: it goes on from there and keeps the first copy. The copy has projects, flows, connections and users,
not the data of the datasources, which the upgrade does not touch.
[Putting it back](https://github.com/JumpAsAService/Tabularia/blob/main/docs/deploy/upgrading.md#when-something-goes-wrong)
takes a technical person. There is no way back to an older version, and `uninstall` removes those copies too.

A copy (`save`) is a zip with the keys, the components, a dump of the database, the files of the S3 storage made here
and the images built for the scripts. It is made without stopping anything: the files are held as they were before the
dump, with those that came during it. It has its final name only after it was read to the end, dump included.

- What the scripts wrote for their own runs and the certificate of the colleagues' connection are not in it. The
  sample databases are made again.
- What was at work when the copy was made shows as stopped after a restart: run it again.
- With an S3 storage of yours, the tables stay in your bucket and are **not** in the copy. Never have two Tabularias
  work on one bucket.
- The answers and the keys in a copy are checked when it is opened, and a file with others in it is refused. The data
  comes back as it is: start only from copies made by you or by people you trust.
- A newer installer takes a copy of an older version, and upgrades it. An older installer refuses a newer copy.
- On a computer with another kind of processor (Intel, ARM), the environments of the Python and R scripts have to be
  built again.

## Sample data

An invented pasta and bakery company, with its order system on PostgreSQL and its CRM on ClickHouse, and a folder
`Sample` in Tabularia with tables, flows, reports and a dashboard. The page and the form propose the largest size that
suits the computer, and you can choose another; `tabularia-installer check` says which one it is. With `--yes` there is
none unless `--samples` asks for it:

| Size | Orders | CRM contacts | Time | Free disk, on top | Advised from |
|---|---|---|---|---|---|
| `small` | 30,000 | 60,000 | about 3 minutes | 1 GB | any computer |
| `medium` | 1 million | 2 million | about ten minutes | 4 GB | 8 GB of memory for Docker, 4 cores |
| `robust` | 12 million | 60 million | about an hour | 20 GB | 20 GB of memory for Docker, 8 cores |
| `massive` | 12 million | 1 billion | a couple of hours | 50 GB | a server |

The memory is Docker's: Docker Desktop has half of the computer's, unless you give it more. A size above the one advised
does load, and its largest flows may stop for memory. For `massive` the installer advises a ClickHouse in the cloud
or on a server, with a storage both can reach: here the rows are loaded, but a flow on a billion of them may stop for
memory or last hours.

Tabularia can be used while they arrive, and they keep arriving if you close the installer. To add them to an
installation that has none: **Add the sample data** in the page, or `tabularia-installer install --samples small`.

## Optional components

Everything works without them. In the page they are under **Advanced options**, in the terminal the form asks about
each one. All but the storage can also be added later: **Add a component** in the page, under **For your IT**, or

    tabularia-installer add

| Component | What it is for |
|---|---|
| your own S3 storage | the data goes there instead of the storage made in the cluster. The bucket must be empty and for Tabularia alone, which clears its own folders by age. Chosen at the start: once there is data in it, it does not change |
| ClickHouse | one more engine for the flows, besides DuckDB: made here, or a server you have. Better with a database for Tabularia alone: it clears by itself its own tables, whose names begin with `_mv_`, and one with a table of yours called like that is refused |
| more ClickHouse servers | each is an engine of its own, to keep heavy work apart |
| scripts and statistics | Python and R in the flows, notebooks, statistical models. Tabularia builds their images and needs a registry to keep them: made here, or yours |
| AI | the assistants, with the key of your provider |
| Git | published flows are written to a branch, or come from it. When they are written, the folder on that branch must be for Tabularia alone: it keeps nothing else in it |
| images for the Container nodes | a Docker registry of yours, whose images the flows can run, each in its own container |

Each one is really tried, with Tabularia's own code, from inside the cluster: the storage is written and read, a
ClickHouse server must read a file from the storage by itself, a registry of yours for the scripts must take a push.
Without the storage, the engine or that registry the installation stops there, before Tabularia has any data, and lets
you change the answers. If one of the others does not answer, Tabularia works all the same, and the installer says what
was not connected and why.

**To see how fast ClickHouse can be, use one in the cloud or on another machine.** Made here it shares processor, memory
and disk with Tabularia, and on a personal computer DuckDB, which is there already, is usually faster: the installer says
so where it is chosen. Here it is fine for trying it out.

**ClickHouse made here** has nothing to fill in: a user that can do only its work, the keys of the storage kept by the
server in a named collection, limits that make a large query spill to disk. It takes about 1 GB of memory more at rest,
and when it works up to a third of Docker's memory, 2 GB at least, unless you say how much: **Memory, in GB** in the page,
`--clickhouse cluster --clickhouse-memory 8` in a script. One query takes at most half of it, all together two thirds. To
change it later: **Add a component**, or `tabularia-installer add --clickhouse cluster --clickhouse-memory 8`. ClickHouse
starts again, the data stays. It cannot have more than Docker has, less 3 GB for the rest of Tabularia. A limit saved in
Tabularia, under **Administration**, **Settings**, wins over these. **A server you have** reads
the storage by itself, and cannot see one that lives in this computer's cluster: it needs your own S3 storage too, one
that both can reach. ClickHouse is not taken away afterwards: there may be flows that run on it.

**The registry of the scripts made here** has a password of its own, only the builds of Tabularia push to it, and the
cluster is told to trust it. **A registry you have** needs its path (`registry.example.com/tabularia`, or
`docker.io/your-name`) and a user that can push. If its certificate is signed by your company's authority, give that
certificate too. The registry does not change afterwards: the images are in it.

Then, in Tabularia: **Administration → Admin → Scripting environments** to build a Python or R environment,
**Administration → Admin → Statistical models** to turn on a group of models. The first build downloads a lot: two or three
minutes for Python, eight to twelve for R, on a laptop. The notebooks open on this computer only, at
`http://notebooks.localhost` and the port of the installation.

From a script:

    tabularia-installer components > components.yaml      # every question, with an example
    AI_APIKEY=… tabularia-installer install --email ada@example.com --yes --components components.yaml

`${NAME}` in the file is read from the environment, so that no key has to be written in it. The keys of what was
connected afterwards (AI, Git, registry, more servers) are kept by Tabularia, encrypted, and the installer forgets them.

## On a cluster of your own

This installer makes its own cluster, and nothing else. For the one of your company follow
[the guides](https://github.com/JumpAsAService/Tabularia/tree/main/docs), which also say how to turn on Python and R,
the statistical models, the notebooks and the data API: they are part of Tabularia, and start switched off.

## Make the files

On Linux, with Go 1.27 or later:

    scripts/release.sh 1.5.11                # the files to download, in dist/
    CGO_ENABLED=0 go build -o dist/tabularia-installer ./cmd/tabularia-installer      # one for this computer
    go test ./...
    scripts/chart.sh ../Tabularia 1.5.11     # only to change the version of Tabularia
    go run ./scripts/licenses                # after a change of go.mod; a test says when it is needed

| Folder | What is in it |
|---|---|
| `engine` | runs steps that depend on each other, together when they can, and tells what happens |
| `install` | the steps: checks, keys, cluster, images, services, Tabularia |
| `cli`, `gui` | the two faces of the same engine |
| `i18n` | every sentence, in English and Italian |
| `licenses` | the licences that go along with the program, inside it |

## Licence

[AGPL-3.0](LICENSE), as Tabularia. Contributions from outside need a written agreement first: open an issue before you
write code.

The program contains software of others, each under its own licence: all the texts are inside it, under «Licences» in
the page (before installing, in **Advanced options**) and in `tabularia-installer licenses`, and here in [licenses/LICENSES.txt](licenses/LICENSES.txt).
What it downloads while it installs, as Docker or the images of PostgreSQL and MinIO, keeps the licence of who makes it.

[terms]: https://www.docker.com/legal/docker-subscription-service-agreement

<!-- Where the files are to be downloaded from: the one address to change. -->
[files]: https://github.com/JumpAsAService/Tabularia-easy-installer/releases/latest
