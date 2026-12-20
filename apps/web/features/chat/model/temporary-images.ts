import type { PendingAttachment } from "@/features/chat/types/chat-runtime";
import type { StreamMessageEvent } from "@/shared/api/conversation-types";

type ImageChunk = Extract<StreamMessageEvent, { type: "temporary_image_chunk" }>;
const extensions = new Map([
  ["image/png", "png"], ["image/jpeg", "jpg"], ["image/webp", "webp"], ["image/gif", "gif"],
]);

// Accumulate only the current request. A rejected or interrupted stream never creates object URLs.
export function temporaryImageCollector() {
  const files: File[] = [];
  let chunks: Uint8Array<ArrayBuffer>[] = [];
  let mime = "";
  let size = 0;
  return {
    append(event: ImageChunk) {
      const ext = extensions.get(event.mime_type);
      if (!ext || event.index !== files.length || files.length >= 10 ||
          (mime && mime !== event.mime_type) || typeof event.last !== "boolean" ||
          !event.b64_json || event.b64_json.length > 256 * 1024) {
        throw new Error("Invalid temporary image chunk");
      }
      const bytes = Uint8Array.from(atob(event.b64_json), (ch) => ch.charCodeAt(0));
      size += bytes.byteLength;
      if (size > 50 * 1024 * 1024) throw new Error("Temporary images too large");
      mime = event.mime_type;
      chunks.push(bytes);
      if (event.last) {
        files.push(new File(chunks, `image-${files.length + 1}.${ext}`, { type: mime }));
        chunks = [];
        mime = "";
      }
    },
    finish(): File[] {
      if (!files.length || chunks.length) throw new Error("Incomplete temporary image response");
      return files;
    },
  };
}

export function temporaryImageAttachment(file: File, id: string): PendingAttachment {
  return {
    fileID: `temporary_${id}`,
    fileName: file.name,
    fileCategory: "image",
    mimeType: file.type,
    detectedMime: file.type,
    sizeBytes: file.size,
    processingStatus: "ready",
    processingReady: true,
    localFile: file,
    previewURL: URL.createObjectURL(file),
  };
}
