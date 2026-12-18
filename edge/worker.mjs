// Bind MEDIA to the private processed bucket. The original bucket is never bound.
const pathRE = /^\/v1\/(\d{10})\/([a-f0-9]{64})\/hls\/([1-9]\d{0,18})\/(master\.m3u8|(?:64|128|256)k\/(?:index\.m3u8|segment_\d{3,}\.ts))$/;
const encoder = new TextEncoder();

export default {
  async fetch(request, env) {
    if (!["GET", "HEAD"].includes(request.method)) return new Response(null, { status: 405 });
    const path = new URL(request.url).pathname;
    if (/^\/artwork\/[A-Z2-7]{26}\.jpg$/.test(path)) {
      const head = request.method === "HEAD";
      const image = await env.MEDIA[head ? "head" : "get"](path.slice(1));
      if (!image) return new Response(null, { status: 404 });
      return new Response(head ? null : image.body, { headers: {
        "Content-Type": "image/jpeg", "Content-Length": String(image.size),
        "Cache-Control": "public, max-age=3600", "X-Content-Type-Options": "nosniff",
      } });
    }
    const match = pathRE.exec(path);
    if (!match || !env.MEDIA_SIGNING_SECRET || env.MEDIA_SIGNING_SECRET.length < 32) {
      return new Response(null, { status: 403 });
    }
    const [, expiry, signature, track, file] = match;
    if (Number(expiry) <= Date.now() / 1000) return new Response(null, { status: 403 });
    const key = await crypto.subtle.importKey("raw", encoder.encode(env.MEDIA_SIGNING_SECRET),
      { name: "HMAC", hash: "SHA-256" }, false, ["verify"]);
    const bytes = Uint8Array.from(signature.match(/../g), b => parseInt(b, 16));
    if (!await crypto.subtle.verify("HMAC", key, bytes, encoder.encode(expiry + "/" + track))) {
      return new Response(null, { status: 403 });
    }

    const name = "hls/" + track + "/" + file;
    const head = request.method === "HEAD";
    const object = head ? await env.MEDIA.head(name) : await env.MEDIA.get(name, { range: request.headers });
    if (!object) return new Response(null, { status: 404 });
    const headers = new Headers({
      "Content-Type": file.endsWith(".ts") ? "video/mp2t" : "application/vnd.apple.mpegurl",
      "Cache-Control": "private, no-store",
      "Accept-Ranges": "bytes",
      "Content-Length": String(object.size),
      "Referrer-Policy": "no-referrer",
    });
    const range = object.range;
    if (!head && range && range.offset != null && range.length != null) {
      headers.set("Content-Range", "bytes " + range.offset + "-" + (range.offset + range.length - 1) + "/" + object.size);
      headers.set("Content-Length", String(range.length));
      return new Response(object.body, { status: 206, headers });
    }
    return new Response(head ? null : object.body, { headers });
  }
};
