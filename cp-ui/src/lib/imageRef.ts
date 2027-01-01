// Client-side check of an image service's image (Plan 4 P2-7). The server is
// the authority (internal/imageref: the Docker reference grammar, and a
// registry host that is a public DNS name, never an IP address, localhost, a
// single-label name or the internal registry); this turns the common
// mistakes into a human message before a round trip. No DOM, no
// import.meta: node runs it in check:logic.

export const IMAGE_HINT = "A public image, for example nginx:alpine, traefik/whoami or ghcr.io/owner/app:1.2. Private registries are not supported yet.";
export const IMAGE_SHAPE_MESSAGE =
  "Enter an image name such as nginx:alpine: lowercase repository name, optional registry host, :tag and @sha256 digest, no spaces.";
export const IMAGE_URL_MESSAGE = "Enter the image name without https:// (for example ghcr.io/owner/app:1.2).";
export const IMAGE_HOST_MESSAGE =
  "The registry must be a public host name such as ghcr.io or docker.io, not an IP address, localhost or an internal name.";

const DOMAIN = /^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)*(?::[0-9]{1,5})?$/;
const COMPONENT = /^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$/;
const TAG = /^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$/;
const DIGEST = /^sha256:[a-f0-9]{64}$/;

export interface ImageRef {
  domain: string; // "" is Docker Hub
  path: string;
  tag: string;
  digest: string;
}

// parseImage mirrors imageref.Parse; null when the reference is not valid.
export function parseImage(raw: string): ImageRef | null {
  const s = raw;
  if (s === "" || s.length > 512 || !/^[\x21-\x7e]+$/.test(s) || s.startsWith("-")) return null;
  let name = s;
  let digest = "";
  const at = s.indexOf("@");
  if (at >= 0) {
    name = s.slice(0, at);
    digest = s.slice(at + 1);
    if (!DIGEST.test(digest)) return null;
  }
  let tag = "";
  const colon = name.lastIndexOf(":");
  if (colon > name.lastIndexOf("/")) {
    tag = name.slice(colon + 1);
    name = name.slice(0, colon);
    if (!TAG.test(tag)) return null;
  }
  if (name === "" || name.length > 255) return null;
  let parts = name.split("/");
  let domain = "";
  if (parts.length > 1 && (/[.:]/.test(parts[0]) || parts[0] === "localhost")) {
    if (!DOMAIN.test(parts[0])) return null;
    const port = parts[0].split(":")[1];
    if (port !== undefined && (Number(port) < 1 || Number(port) > 65535)) return null;
    domain = parts[0];
    parts = parts.slice(1);
    // SEC-5 (P2-7 fix round): a Docker Hub name with a port is refused.
    if (port !== undefined && ["docker.io", "index.docker.io", "registry-1.docker.io"].includes(domain.split(":")[0].toLowerCase())) return null;
  }
  if (!parts.every((p) => COMPONENT.test(p))) return null;
  return { domain, path: parts.join("/"), tag, digest };
}

// hostLooksInternal: an IP literal, localhost, a numeric last label or a
// single label (the API refuses them without DNS; the worker also refuses a
// name that resolves to a private address).
function hostLooksInternal(domain: string): boolean {
  const host = domain.split(":")[0].toLowerCase();
  if (host === "localhost" || host.endsWith(".localhost") || host === "localhost.localdomain") return true;
  if (!host.includes(".")) return true;
  const last = host.slice(host.lastIndexOf(".") + 1);
  return /^(0x[0-9a-f]*|[0-9]+)$/.test(last);
}

// imageProblem returns a message for an image that cannot work, or null when
// the value is empty (the required check handles that) or looks valid.
export function imageProblem(raw: string): string | null {
  const s = raw.trim();
  if (s === "") return null;
  if (/^[a-z]+:\/\//i.test(s)) return IMAGE_URL_MESSAGE;
  const ref = parseImage(s);
  if (!ref) return IMAGE_SHAPE_MESSAGE;
  if (ref.domain !== "" && hostLooksInternal(ref.domain)) return IMAGE_HOST_MESSAGE;
  return null;
}

// defaultImageName mirrors the API's derived name of an image service: the
// repository's last path component, lowercase letters and digits with
// single dashes ("ghcr.io/o/my_app:1" -> "my-app"); "image" when the image
// is not valid, "app" when nothing is left (as defaultServiceName in Go).
export function defaultImageName(raw: string): string {
  const ref = parseImage(raw.trim());
  if (!ref) return "image";
  const seg = ref.path.slice(ref.path.lastIndexOf("/") + 1);
  const out = seg.replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 63).replace(/-+$/, "");
  return out === "" ? "app" : out;
}
