"""Tries the object storage, and an outside ClickHouse if there is one, from inside the
cluster and with Tabularia's own code: what works here works there. It leaves nothing
behind, and its last line says how it went."""
import json
import os
import uuid


def others(cfg):
    """A table Tabularia would take for an old copy of its own, by how its name begins, and
    drop. Its own are a prefix and 32 hexadecimal digits."""
    from app.engine.clickhouse_check import _client

    client = _client(cfg, cfg.username, cfg.password.get_secret_value())
    try:
        return client.command(
            "SELECT min(name) FROM system.tables WHERE database = {db:String} AND match(name, '^_mvs?_') "
            "AND NOT match(name, '^(_mv_|_mvs_.+_)[0-9a-f]{32}(_tmp_[0-9a-f]{8})?$')",
            parameters={"db": cfg.matview_database})
    except Exception:  # who may not list the tables does not drop them either
        return None
    finally:
        client.close()


def tried():
    from app.core.config import get_settings
    from app.utils import StorageService

    cfg = get_settings()
    s3, bucket = StorageService(quick=True).client, cfg.storage.bucket
    key = "tmp/tabularia-installer/" + uuid.uuid4().hex
    doing = "write"
    if os.environ.get("INSTALLER_NEW"):
        # a key may list some folders only. What it cannot list Tabularia does not clear either
        for folder in ("", "exports/", "cache/", "tmp/", "raw/", "datasets/", "out/", "backups/"):
            try:
                found = s3.list_objects_v2(Bucket=bucket, Prefix=folder, MaxKeys=1).get("Contents")
            except Exception:
                continue
            if found:
                return {"ok": False, "step": "storage_used", "detail": found[0]["Key"]}
    try:
        s3.put_object(Bucket=bucket, Key=key, Body=b"tabularia")
        doing = "read"
        if s3.get_object(Bucket=bucket, Key=key)["Body"].read() != b"tabularia":
            raise ValueError("what was read is not what was written")
        doing = "list"
        s3.list_objects_v2(Bucket=bucket, Prefix=key)
        doing = "delete"
        s3.delete_object(Bucket=bucket, Key=key)
    except Exception as e:
        return {"ok": False, "step": "storage", "detail": f"{doing}: {e}"}
    if not cfg.clickhouse_external.enabled:
        return {"ok": True}
    from app.engine.clickhouse_check import check

    steps = check(cfg.clickhouse_external)["steps"]
    for s in steps:
        if not s["ok"]:
            return {"ok": False, "step": "clickhouse_" + s["step"], "detail": f'{s["step"]}: {s["detail"]}'}
    if table := others(cfg.clickhouse_external):
        return {"ok": False, "step": "clickhouse_used", "detail": table}
    return {"ok": True, "version": steps[0]["detail"]}


print("\n" + json.dumps(tried()), flush=True)
