import assert from "node:assert/strict";
import test from "node:test";

import { temporaryImageAttachment, temporaryImageCollector } from "../features/chat/model/temporary-images.ts";

const part = { index: 0, mime_type: "image/png", b64_json: btoa("first"), last: false };

test("temporary image chunks become editable Files only when complete", async () => {
  const stream = temporaryImageCollector();
  stream.append(part);
  assert.throws(() => stream.finish());
  stream.append({ ...part, b64_json: btoa("second"), last: true });
  stream.append({ ...part, index: 1, mime_type: "image/jpeg", last: true });
  const [file, other] = stream.finish();
  assert.equal(await file.text(), "firstsecond");
  assert.equal(other.type, "image/jpeg");
  assert.equal(await other.text(), "first");
  const source = temporaryImageAttachment(file, "source");
  const edit = temporaryImageAttachment(source.localFile, "edit");
  assert.equal(edit.localFile, file);
  assert.notEqual(source.fileID, edit.fileID);
  assert.notEqual(source.previewURL, edit.previewURL);
  URL.revokeObjectURL(edit.previewURL);
  assert.equal(await (await fetch(source.previewURL)).text(), "firstsecond");
  URL.revokeObjectURL(source.previewURL);
  await assert.rejects(fetch(source.previewURL));
});

test("reject incomplete, out-of-order, mixed MIME and oversized image events", () => {
  const stream = temporaryImageCollector();
  assert.throws(() => stream.finish());
  stream.append(part);
  for (const bad of [
    { index: 1 }, { mime_type: "image/jpeg" }, { mime_type: "image/svg+xml" },
    { b64_json: "!" }, { b64_json: "x".repeat(256 * 1024 + 1) }, { last: "true" },
  ]) {
    assert.throws(() => stream.append({ ...part, ...bad }));
  }
  assert.throws(() => stream.finish());
});
