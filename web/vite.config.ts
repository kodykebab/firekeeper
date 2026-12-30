import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// For development, run `fk ui --no-browser --port 7480`, then `npm run dev`, and open the same
// `#code=` on the address of Vite.
const cli = "http://127.0.0.1:7480";
const proxy = { target: cli, changeOrigin: true, headers: { Origin: cli } };

export default defineConfig(({ mode }) => ({
  base: mode === "bonfire" ? "/bonfire/" : "/",
  plugins: [react()],
  resolve: { alias: { "./appearance.scss": fileURLToPath(new URL(mode === "bonfire" ? "./src/bonfire.scss" : "./src/carbon.scss", import.meta.url)) } },
  server: { proxy: { "/firekeeper.v1": proxy, "/session": proxy, "/appearance": proxy, "/terminal": { ...proxy, ws: true } } },
  css: { preprocessorOptions: { scss: { quietDeps: true } } },
  build: { outDir: mode === "bonfire" ? "dist/bonfire" : "dist", chunkSizeWarningLimit: 800 },
}));
