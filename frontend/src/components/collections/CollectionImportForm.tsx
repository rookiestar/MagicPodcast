"use client";

import { useEffect, useRef, useState, type FormEvent } from "react";
import { IconDownload } from "@tabler/icons-react";
import {
  collectionErrorMessage,
  confirmCollectionImport,
  previewCollection,
} from "@/lib/collections";
import { toast } from "@/lib/toast";

export default function CollectionImportForm({
  onImported,
}: {
  onImported: (id: number) => void;
}) {
  const [url, setUrl] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const pending = useRef<AbortController | null>(null);
  useEffect(() => () => pending.current?.abort(), []);

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (pending.current || !url.trim()) return;
    const request = new AbortController();
    pending.current = request;
    setBusy(true);
    setError("");
    try {
      const preview = await previewCollection(url.trim(), request.signal);
      if (request.signal.aborted) return;
      // 保存时由服务端再次判断重复，覆盖预读与保存之间清单被删除或导入的情况。
      const result = await confirmCollectionImport(preview.preview_id);
      if (request.signal.aborted) return;
      if (result.duplicate) toast.info("这份清单已导入，已打开已有清单。");
      else
        toast.success(
          `已导入「${preview.title}」，共读取 ${preview.read_count} 集。`,
        );
      setUrl("");
      onImported(result.collection_id);
    } catch (caught) {
      if (!request.signal.aborted) {
        setError(collectionErrorMessage(caught, "导入失败，请重试。"));
      }
    } finally {
      pending.current = null;
      if (!request.signal.aborted) setBusy(false);
    }
  }

  return (
    <form className="collection-import" onSubmit={submit} aria-label="导入清单">
      <div className="collection-import-fields">
        <input
          className="editorial-field"
          type="url"
          aria-label="小宇宙清单链接"
          aria-describedby={error ? "collection-import-error" : undefined}
          placeholder="粘贴小宇宙清单链接"
          value={url}
          onChange={(event) => {
            setUrl(event.target.value);
            setError("");
          }}
          disabled={busy}
          required
        />
        <button
          className="editorial-btn editorial-btn--primary"
          disabled={!url.trim() || busy}
        >
          <IconDownload size={18} aria-hidden="true" />
          <span>{busy ? "正在导入…" : "导入清单"}</span>
        </button>
      </div>
      {error && (
        <p
          className="collection-form-error"
          id="collection-import-error"
          role="alert"
        >
          {error}
        </p>
      )}
    </form>
  );
}
