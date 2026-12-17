import { defineConfig } from "vite";
import preact from "@preact/preset-vite";

// In development the Go server (LAB_ADDR=127.0.0.1:8080) answers /api, including WebSockets.
export default defineConfig({
  plugins: [preact()],
  server: { proxy: { "/api": { target: "http://127.0.0.1:8080", ws: true } } },
  build: { chunkSizeWarningLimit: 900 },
});
