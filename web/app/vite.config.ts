import path from "node:path";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// The server serves everything from one origin, so in development the Vite dev
// server has to look like that origin too: it owns the page and proxies the
// API, auth and report paths to the Go server. Set base_url in config.yml to
// this dev server's URL (with dev: true) so cookies and redirects line up.
//
// `mise run dev` picks a free-per-worktree port and passes it as WEB_PORT, and
// the Go server's address as PR_DEV_BACKEND. Outside mise the defaults apply.
// strictPort: if the port is taken, fail instead of silently moving to another
// one, because base_url (and the OAuth callback) must match this port.
const backend = process.env.PR_DEV_BACKEND ?? "http://127.0.0.1:8080";
const proxied = ["/pagereport.v1.", "/auth", "/p", "/healthz"];

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: { "@": path.resolve(import.meta.dirname, "./src") },
  },
  server: {
    port: Number(process.env.WEB_PORT ?? 5173),
    strictPort: true,
    proxy: Object.fromEntries(
      proxied.map((p) => [p, { target: backend, changeOrigin: false }]),
    ),
  },
  build: {
    // Emitted into the directory web/app.go embeds.
    outDir: "dist",
    emptyOutDir: true,
  },
});
