package install

import (
	"context"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/JumpAsAService/tabularia-installer/engine"
)

// The answers about ClickHouse. The one made here needs no address, no password and no
// storage to be told: they are this installation's, so they cannot be wrong.
const (
	NoClickHouse   = "none"
	ClickHouseHere = "cluster"
)

const (
	clickhouseImage = "clickhouse/clickhouse-server:24.8"
	clickhouseUser  = "tabularia"
	clickhouseDB    = "tabularia"
	collection      = "tabularia_s3" // where ClickHouse keeps the keys of the storage
	storageURL      = "http://minio." + depsNS + ".svc.cluster.local:9000"
	storageUser     = "root"
	storageBucket   = "tabularia"
)

// clickhouseMemory is what the server may take: a quarter of what Docker has, and never so
// little that it does not work or so much that this computer does nothing else.
func clickhouseMemory(docker int64) int64 {
	return min(max(docker/4, 2*gb), 16*gb) >> 20 << 20
}

// clickhouseValues are the engine's settings. With a limit for each query Tabularia has the
// server spill to disk (grace_hash for the joins) instead of running out of memory.
func clickhouseValues(memory int64) vals {
	return vals{
		"enabled": true, "host": "clickhouse." + depsNS + ".svc.cluster.local", "port": 8123, "secure": false,
		"database": clickhouseDB, "username": clickhouseUser,
		"transport": "s3", "s3Endpoint": storageURL, "s3NamedCollection": collection,
		"maxMemoryUsage": memory / 3, "maxMemoryUsageForUser": memory * 2 / 3,
	}
}

// clickhouseTry reads the storage as Tabularia will: that user, those keys. It asks for a
// file that is not there, and leaves nothing behind.
const clickhouseTry = "SELECT count() FROM s3(" + collection + ", url = '" + storageURL + "/" + storageBucket + "/**.tabularia-installer', format = 'LineAsString', structure = 'line String')"

// clickhouseStep brings the server up, already set up (assets/clickhouse.yaml), and has it
// read the storage.
func clickhouseStep(h Home, memory func() int64) engine.Step {
	return engine.Step{ID: StepClickHouse, Needs: []string{StepStorage}, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		k, err := connect(h)
		if err != nil {
			return engine.Msg{}, err
		}
		keys, err := h.Keys()
		if err != nil {
			return engine.Msg{}, engine.Fail("keys_lost", err, "file", h.KeysFile())
		}
		if err := k.secret(ctx, "clickhouse", map[string]string{"password": keys.ClickHouse, "storage-key": keys.Storage}); err != nil {
			return engine.Msg{}, err
		}
		r.Note(engine.M("note.service"))
		if err := k.apply(ctx, "clickhouse.yaml", "MEMORY", strconv.FormatInt(memory()>>20, 10)+"Mi"); err != nil {
			return engine.Msg{}, err
		}
		if err := k.waitFor(ctx, depsNS, "app=clickhouse", 15*time.Minute, func(int, int, []string) {}); err != nil {
			return engine.Msg{}, err
		}
		r.Note(engine.M("note.clickhouse_storage"))
		if err := k.inPod(ctx, "clickhouse", nil, io.Discard, "clickhouse-client", "--query", "CREATE DATABASE IF NOT EXISTS "+clickhouseDB); err != nil {
			return engine.Msg{}, engine.Fail("clickhouse_setup", err)
		}
		// the password goes in from the standard input: a command line is there for all to read
		try := `read -r CLICKHOUSE_PASSWORD; export CLICKHOUSE_PASSWORD; exec clickhouse-client --user "$1" --query "$2"`
		if err := k.inPod(ctx, "clickhouse", strings.NewReader(keys.ClickHouse+"\n"), io.Discard, "sh", "-c", try, "sh", clickhouseUser, clickhouseTry); err != nil {
			return engine.Msg{}, engine.Fail("clickhouse_storage", err)
		}
		return engine.M("done.clickhouse"), nil
	}}
}
