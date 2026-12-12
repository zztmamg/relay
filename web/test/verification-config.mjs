// Live browser checks are opt-in. Never infer a host or fetch a credential over SSH.
const url = process.env.RELAY_VERIFY_URL;
if (!url) throw new Error('Set RELAY_VERIFY_URL to the HTTPS origin to verify');
const target = new URL(url);
if (target.protocol !== 'https:' || target.username || target.password ||
    target.pathname !== '/' || target.search || target.hash) {
  throw new Error('RELAY_VERIFY_URL must be a plain HTTPS origin');
}
export const origin = target.origin;
export const token = process.env.RELAY_VERIFY_TOKEN;
if (!token) throw new Error('Set RELAY_VERIFY_TOKEN for this check');
