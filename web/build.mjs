import { copyFile, mkdir } from "node:fs/promises";
import { build } from "esbuild";

await mkdir("dist", { recursive: true });
await Promise.all([
  build({ entryPoints: ["src/app.ts"], outfile: "dist/app.js", bundle: true, target: "es2022" }),
  copyFile("src/index.html", "dist/index.html"),
  copyFile("src/app.css", "dist/app.css"),
]);
