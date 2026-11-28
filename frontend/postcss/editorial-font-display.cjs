const editorialFamilies = new Set([
  "LXGW WenKai Screen",
  "Newsreader Variable",
  "IBM Plex Sans Variable",
  "IBM Plex Mono",
]);

module.exports = () => ({
  postcssPlugin: "editorial-font-display",
  AtRule: {
    "font-face": (face) => {
      const family = face.nodes.find((node) => node.prop === "font-family");
      if (!editorialFamilies.has(family?.value.replace(/^['"]|['"]$/g, ""))) {
        return;
      }

      // Keep the package's source URLs, weights, and character ranges intact.
      const display = face.nodes.find((node) => node.prop === "font-display");
      if (display) display.value = "optional";
      else face.append({ prop: "font-display", value: "optional" });
    },
  },
});
