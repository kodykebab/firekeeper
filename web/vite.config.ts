import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// For development, run `fk ui --no-browser --port 7480`, then `npm run dev`, and open the same
// `#code=` on the address of Vite.
const cli = "http://127.0.0.1:7480";
const proxy = { target: cli, changeOrigin: true, headers: { Origin: cli } };

export default defineConfig({
  plugins: [react()],
  server: { proxy: { "/firekeeper.v1": proxy, "/session": proxy, "/terminal": { ...proxy, ws: true } } },
  css: { preprocessorOptions: { scss: { quietDeps: true } } },
  build: { chunkSizeWarningLimit: 800 },
});
