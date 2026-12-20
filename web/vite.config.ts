import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

const server = "http://localhost:4400";

export default defineConfig({
  plugins: [react()],
  // The build empties dist/, which must keep .gitkeep for go:embed, so the Makefile restores it.
  build: { chunkSizeWarningLimit: 1500 },
  server: {
    // The server only accepts requests from its own origin.
    proxy: { "/api": { target: server, changeOrigin: true, headers: { origin: server } } },
  },
});
