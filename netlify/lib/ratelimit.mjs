export class RateLimiter {
  constructor(limit = 10, windowMs = 60_000, now = () => Date.now()) {
    this.limit = limit > 0 ? limit : 10;
    this.windowMs = windowMs > 0 ? windowMs : 60_000;
    this.now = now;
    this.buckets = new Map();
  }

  allow(key) {
    const now = this.now();
    const cutoff = now - this.windowMs;
    const prev = this.buckets.get(key) ?? [];
    const kept = prev.filter((t) => t > cutoff);

    if (kept.length >= this.limit) {
      this.buckets.set(key, kept);
      return false;
    }

    kept.push(now);
    this.buckets.set(key, kept);

    if (this.buckets.size > 1024) {
      for (const [k, times] of this.buckets.entries()) {
        if (times.length === 0 || times[times.length - 1] <= cutoff) {
          this.buckets.delete(k);
        }
      }
    }
    return true;
  }
}

export function clientIP(req, context) {
  const nfIp = req.headers.get("x-nf-client-connection-ip")?.trim();
  if (nfIp) return nfIp;

  const ctxIp = typeof context?.ip === "string" ? context.ip.trim() : "";
  if (ctxIp) return ctxIp;

  const xff = req.headers.get("x-forwarded-for")?.trim();
  if (xff) {
    const first = xff.split(",")[0]?.trim();
    if (first) return first;
  }

  const xri = req.headers.get("x-real-ip")?.trim();
  if (xri) return xri;

  return "unknown";
}
