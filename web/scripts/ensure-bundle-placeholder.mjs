import { existsSync, mkdirSync, statSync, writeFileSync } from "node:fs";

const GITKEEP_PATH = "bundle/.gitkeep";
const GITKEEP_CONTENT = "# Keep this directory available for Go's //go:embed all:bundle on a clean checkout.\n";

mkdirSync("bundle", { recursive: true });
if (!existsSync(GITKEEP_PATH) || statSync(GITKEEP_PATH).size === 0) {
  writeFileSync(GITKEEP_PATH, GITKEEP_CONTENT, "utf8");
}
