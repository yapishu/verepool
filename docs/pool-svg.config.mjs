// Render the diagram with Mermaid CLI and SVGO from the repository root.
// mmdc -i docs/pool.mmd -o /tmp/pool.svg -b transparent
// svgo --config docs/pool-svg.config.mjs -i /tmp/pool.svg -o web/pool.svg
export default {
  multipass: true,
  plugins: [
    { name: "preset-default", params: { overrides: { inlineStyles: { onlyMatchedOnce: false } } } },
    // Use SVG presentation attributes under the pool's content security policy.
    "convertStyleToAttrs", "removeStyleElement", "removeDimensions",
    { name: "removeAttrs", params: { attrs: ["class", "style", "data-.*"] } },
  ],
};
