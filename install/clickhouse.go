package install

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

const (
	clickhouseUser = "tabularia"
	clickhouseDB   = "tabularia"
	collection     = "tabularia_s3" // where ClickHouse keeps the keys of the storage
	storageURL     = "http://minio." + depsNS + ".svc.cluster.local:9000"
	storageUser    = "root"
	storageBucket  = "tabularia"
)

// storage of the installation: the person's, or the one made here.
func (o Options) storage(k *Keys) Answers {
	if a := o.Extras.one(Storage); a != nil {
		return a
	}
	return Answers{"endpoint": storageURL, "bucket": storageBucket, "region": "us-east-1", "accessKey": storageUser, "secretKey": k.Storage}
}

// made counts the ClickHouse servers to make here.
func (x Extras) made() (n int) {
	for _, id := range []string{ClickHouse, Servers} {
		for _, a := range x[id] {
			if a["where"] == Here {
				n++
			}
		}
	}
	return n
}

// leastClickHouse is the least it works with: below, the server stops the queries for its own
// needs.
const leastClickHouse = 2 * gb

// clickhouseMemory is what a server made here may take: what the person said, or else a
// third of what Docker has when it is one, less than half all together, and never so little
// that it does not work or so much that this computer does nothing else.
func (o Options) clickhouseMemory(a Answers, docker int64) int64 {
	if said := sizeOf(a); said > 0 {
		return max(said, leastClickHouse)
	}
	n := max(1, o.Extras.made())
	return min(max(docker/int64(1+2*n), leastClickHouse), 16*gb) >> 20 << 20
}

// sizeOf is the memory said of a server, in bytes; 0 when it was not.
func sizeOf(a Answers) int64 {
	n, _ := strconv.ParseInt(a["memory"], 10, 64)
	return n * gb
}

// mostClickHouse is what the servers made here can have together: the rest of Tabularia, and
// the system in the node, need theirs.
func mostClickHouse(docker int64) int64 { return max((docker-3*gb)/gb*gb, leastClickHouse) }

// memoryAsked is what the servers made here would take together, and whether the person said
// it of any of them.
func (o Options) memoryAsked(docker int64) (all int64, said bool) {
	for _, id := range []string{ClickHouse, Servers} {
		for _, a := range o.Extras[id] {
			if a["where"] == Here {
				all += o.clickhouseMemory(a, docker)
				said = said || sizeOf(a) > 0
			}
		}
	}
	return all, said
}

// connection to a ClickHouse server, as Tabularia wants it.
type connection struct {
	host, database, username, password, s3, collection string
	port                                               int
	secure                                             bool
	query, user                                        int64 // the most memory: one query, all of them
}

// serverOf gives the connection to a server: one made here, called name, or the person's.
// With a limit for each query Tabularia has the server spill to disk (grace_hash for the
// joins) instead of running out of memory. One made here is for a few people: a single query
// may have half of it.
func serverOf(a Answers, name string, s3 Answers, k *Keys, memory int64) connection {
	if a["where"] == Here {
		return connection{host: name + "." + depsNS + ".svc.cluster.local", port: 8123, database: clickhouseDB, username: clickhouseUser, password: k.ClickHouse,
			s3: s3["endpoint"], collection: collection, query: memory / 2, user: memory * 2 / 3}
	}
	port, _ := strconv.Atoi(a["port"])
	return connection{host: a["host"], port: port, secure: a["secure"] == "true", database: a["database"], username: a["username"], password: a["password"],
		s3: cmp.Or(a["s3Endpoint"], s3["endpoint"]), collection: a["collection"], query: sizeOf(a) / 3, user: sizeOf(a) * 2 / 3}
}

// clickhouseTry reads the storage as Tabularia will: that user, those keys. It asks for a
// file that is not there, and leaves nothing behind.
func clickhouseTry(s3 Answers) string {
	url := strings.TrimRight(s3["endpoint"], "/") + "/" + s3["bucket"] + "/**.tabularia-installer"
	return "SELECT count() FROM s3(" + collection + ", url = " + quoted(url) + ", format = 'LineAsString', structure = 'line String')"
}

// quoted is a text as ClickHouse reads it in a query.
func quoted(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// clickhouseStep has the engine there before Tabularia looks for it: made here, or the
// person's, which must see the same storage.
func clickhouseStep(o Options, h Home, docker func() int64) engine.Step {
	needs := []string{StepStorage}
	if o.From != "" { // which starts the storage again
		needs = append(needs, StepRefill)
	}
	return engine.Step{ID: ClickHouse, Needs: needs, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		k, err := connect(h)
		if err != nil {
			return engine.Msg{}, err
		}
		keys, err := h.Keys()
		if err != nil {
			return engine.Msg{}, err
		}
		a, s3 := o.Extras.one(ClickHouse), o.storage(keys)
		if a["where"] == Here {
			if err := k.makeClickHouse(ctx, r, ClickHouse, s3, keys, o.clickhouseMemory(a, docker())); err != nil {
				return engine.Msg{}, err
			}
			return engine.M("done.clickhouse"), nil
		}
		r.Note(engine.M("note.clickhouse_try"))
		s := serverOf(a, ClickHouse, s3, keys, 0)
		version, err := k.try(ctx, s3, &s, false)
		if err != nil {
			return engine.Msg{}, err
		}
		return engine.M("done.clickhouse_theirs", "version", version), nil
	}}
}

// makeClickHouse brings a server up, already set up (assets/clickhouse.yaml), and has it
// read the storage.
func (k *clients) makeClickHouse(ctx context.Context, r *engine.Reporter, name string, s3 Answers, keys *Keys, memory int64) error {
	secret := map[string]string{"password": keys.ClickHouse, "storage-user": s3["accessKey"], "storage-key": s3["secretKey"]}
	if err := k.setSecret(ctx, "clickhouse", secret); err != nil {
		return err
	}
	r.Note(engine.M("note.service"))
	print := sha256.Sum256([]byte(s3["accessKey"] + "\n" + s3["secretKey"])) // other keys start it again
	if err := k.apply(ctx, "clickhouse.yaml", "@name@", name, "@memory@", strconv.FormatInt(memory>>20, 10)+"Mi", "@keys@", hex.EncodeToString(print[:8])); err != nil {
		return err
	}
	if err := k.waitFor(ctx, depsNS, "app="+name, 15*time.Minute, func(int, int, []string) {}); err != nil {
		return err
	}
	r.Note(engine.M("note.clickhouse_storage"))
	if err := k.exec(ctx, name, "clickhouse", nil, io.Discard, "clickhouse-client", "--query", "CREATE DATABASE IF NOT EXISTS "+clickhouseDB); err != nil {
		return engine.Fail("clickhouse_setup", err)
	}
	// the password goes in from the standard input: a command line is there for all to read
	try := `read -r CLICKHOUSE_PASSWORD; export CLICKHOUSE_PASSWORD; exec clickhouse-client --user "$1" --query "$2"`
	if err := k.exec(ctx, name, "clickhouse", strings.NewReader(keys.ClickHouse+"\n"), io.Discard, "sh", "-c", try, "sh", clickhouseUser, clickhouseTry(s3)); err != nil {
		return engine.Fail("clickhouse_storage", err)
	}
	return nil
}
