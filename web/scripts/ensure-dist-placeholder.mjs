import { existsSync, mkdirSync, statSync, writeFileSync } from "node:fs";

const GITKEEP_PATH = "dist/.gitkeep";
const GITKEEP_CONTENT = "# Keep this directory available for Go's //go:embed all:dist on a clean checkout.\n";

mkdirSync("dist", { recursive: true });
if (!existsSync(GITKEEP_PATH) || statSync(GITKEEP_PATH).size === 0) {
  writeFileSync(GITKEEP_PATH, GITKEEP_CONTENT, "utf8");
}
