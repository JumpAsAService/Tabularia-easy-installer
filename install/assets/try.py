"""Tries the object storage, and an outside ClickHouse if there is one, from inside the
cluster and with Tabularia's own code: what works here works there. It leaves nothing
behind, and its last line says how it went."""
import json
import os
import uuid


def tried():
    from app.core.config import get_settings
    from app.utils import StorageService

    cfg = get_settings()
    s3, bucket = StorageService(quick=True).client, cfg.storage.bucket
    key = "tmp/tabularia-installer/" + uuid.uuid4().hex
    doing = "write"
    if os.environ.get("INSTALLER_NEW"):
        try:
            found = s3.list_objects_v2(Bucket=bucket, MaxKeys=1).get("Contents")
        except Exception:  # a key that may only list some folders: nothing can be said
            found = None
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
    return {"ok": True, "version": steps[0]["detail"]}


print("\n" + json.dumps(tried()), flush=True)
