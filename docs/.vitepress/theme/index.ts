import type { Theme } from "vitepress";
import DefaultTheme from "vitepress/theme";
import { h } from "vue";
import "./custom.css";

// The wordmark goes in the nav title's own slot, so the title keeps its link to the site root.
const theme: Theme = {
  extends: DefaultTheme,
  Layout: () =>
    h(DefaultTheme.Layout, null, {
      "nav-bar-title-before": () =>
        h("span", { class: "docs-wordmark", role: "img", "aria-label": "woofx3 docs" }, [
          h("span", { class: "woof" }, "woof"),
          h("span", { class: "x3" }, "x3"),
          h("span", { class: "label" }, "docs"),
        ]),
    }),
};

export default theme;
