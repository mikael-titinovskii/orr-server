import { defineConfig, loadEnv } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// The Go API listens on 8788. Proxying /api through the dev
// server keeps the browser same-origin, so no CORS is needed on the API and the
// frontend's fetch paths match what a single-origin deployment will serve.
//
// In the compose stack the dev server runs in its own container, where the API
// is not on localhost but on the compose network; ORR_API_TARGET names it.
// ORR_VITE_POLL opts into polling, because a Windows bind mount does not
// reliably deliver the file events HMR depends on.
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, ".", "");
  const apiTarget = env.ORR_API_TARGET || "http://127.0.0.1:8788";
  const proxy = {
    "/api": { target: apiTarget, changeOrigin: false },
  };
  return {
    plugins: [react(), tailwindcss()],
    server: {
      proxy,
      watch: env.ORR_VITE_POLL === "1" ? { usePolling: true } : undefined,
    },
    // `pnpm preview` serves the production bundle in web/dist with the same
    // proxy, so the browser stays same-origin there too.
    preview: {
      proxy,
    },
  };
});
