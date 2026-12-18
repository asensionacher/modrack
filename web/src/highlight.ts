import { refractor } from "refractor/all";
import rehypePrism from "rehype-prism-plus/all";

refractor.alias({ hcl: ["terraform", "tf"] });

export default rehypePrism;
