import ReactMarkdown from "react-markdown";
import rehypePrism from "./highlight";

export default function CodeSnippet({ code, language }: { code: string; language: string }) {
  const fence = "`".repeat(Math.max(3, ...[...code.matchAll(/`+/g)].map((match) => match[0].length + 1)));
  return <ReactMarkdown rehypePlugins={[[rehypePrism, { ignoreMissing: true }]]}>{`${fence}${language}\n${code}\n${fence}`}</ReactMarkdown>;
}
