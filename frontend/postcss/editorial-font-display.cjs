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
      const familyName = family?.value.replace(/^['"]|['"]$/g, "");
      if (!editorialFamilies.has(familyName)) {
        return;
      }

      // Prepared editorial headings wait for this face before applying it. A separate
      // family avoids the optional face's first-paint cutoff elsewhere.
      if (familyName === "Newsreader Variable") {
        const reportFace = face.cloneAfter();
        reportFace.walkDecls("font-family", (declaration) => {
          declaration.value = '"Report Newsreader"';
        });
      }

      // Keep the package's source URLs, weights, and character ranges intact.
      const display = face.nodes.find((node) => node.prop === "font-display");
      if (display) display.value = "optional";
      else face.append({ prop: "font-display", value: "optional" });
    },
  },
});
