import test from "node:test";
import assert from "node:assert/strict";
import { createHmac } from "node:crypto";
import { readFile } from "node:fs/promises";
import worker from "./worker.mjs";

const secret = "0123456789abcdef0123456789abcdef";
function signed(expiry) {
  const mac = createHmac("sha256", secret).update(expiry + "/17").digest("hex");
  return "https://media.example/v1/" + expiry + "/" + mac + "/hls/17/master.m3u8";
}
const master = process.env.TEST_STREAM || signed(Math.floor(Date.now()/1000)+1800);
const track = master.split("/").at(-2);
const env = {
  MEDIA_SIGNING_SECRET: secret,
  MEDIA: {
    async get(key) {
      assert.ok(key.startsWith("hls/" + track + "/"));
      const file = key.split("/").slice(2).join("/");
      const body = process.env.TEST_HLS ? await readFile(process.env.TEST_HLS + "/" + file)
        : Buffer.from(file.endsWith(".ts") ? "G" : "#EXTM3U");
      return { body, size: body.length };
    }
  }
};
const get = url => worker.fetch(new Request(url), env);

test("signed HLS path covers only this track", async () => {
  for (const url of [signed(1000000000), master.replace("/hls/"+track+"/", "/hls/999"+track+"/"),
                     master.replace("master.m3u8","other.file"), master.replace("/v1/", "/v1/0")]) {
    assert.equal((await get(url)).status,403);
  }
  const playlist = await (await get(master)).text();
  assert.match(playlist,/^#EXTM3U/);
  for (const rate of ["64k","128k","256k"]) {
    const variant = new URL(rate+"/index.m3u8",master);
    if (process.env.TEST_HLS) assert.ok(playlist.includes(rate+"/index.m3u8"));
    const index = await (await get(variant)).text();
    assert.match(index,/^#EXTM3U/);
    if (process.env.TEST_HLS) assert.ok(index.includes("segment_000.ts"));
    const segment = await get(new URL("segment_000.ts",variant));
    assert.equal(segment.status,200);
    assert.equal(new Uint8Array(await segment.arrayBuffer())[0],0x47);
  }
});

import { createServer } from "node:http";
import { execFile } from "node:child_process";
import { promisify } from "node:util";

test("FFmpeg decodes generated HLS through the signed edge route", { skip: !process.env.TEST_HLS }, async () => {
  const server = createServer(async (req, res) => {
    try {
      const response = await get("https://media.example" + req.url);
      res.writeHead(response.status, Object.fromEntries(response.headers));
      res.end(Buffer.from(await response.arrayBuffer()));
    } catch {
      res.writeHead(500).end();
    }
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  try {
    const url = "http://127.0.0.1:" + server.address().port + new URL(master).pathname;
    const { stdout } = await promisify(execFile)("ffmpeg",
      ["-v", "error", "-i", url, "-map", "0:a:0", "-ac", "1", "-ar", "8000", "-f", "s16le", "pipe:1"],
      { encoding: "buffer", timeout: 10000 });
    assert.ok(stdout.length >= 7 * 8000 * 2);
  } finally {
    server.close();
  }
});

test("public artwork cannot expose audio objects", async () => {
  const url = "https://media.example/artwork/" + "A".repeat(26) + ".jpg";
  const binding = { MEDIA: { get: async () => ({ body: "jpg", size: 3 }) } };
  const image = await worker.fetch(new Request(url), binding);
  assert.equal(image.status, 200);
  assert.equal(image.headers.get("Content-Type"), "image/jpeg");
  assert.equal((await worker.fetch(new Request(url + ".ts"), binding)).status, 403);
  assert.equal((await worker.fetch(new Request("https://media.example/hls/1/master.m3u8"), binding)).status, 403);
});
