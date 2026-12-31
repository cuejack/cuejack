import { cloudflareTest } from "@cloudflare/vitest-plugin";
import { defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [
    cloudflareTest({
      wrangler: { configPath: "./wrangler.jsonc" },
      // The ingress's head timeout is 3 s and a request's lifetime 6 s in
      // the tests.
      miniflare: { bindings: { INGRESS_TIMEOUTS_MS: "3000,6000" } },
    }),
  ],
});
