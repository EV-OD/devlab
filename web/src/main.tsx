import { render } from "preact";
import "@fontsource-variable/bricolage-grotesque";
import "@fontsource/atkinson-hyperlegible/400.css";
import "@fontsource/atkinson-hyperlegible/400-italic.css";
import "@fontsource/atkinson-hyperlegible/700.css";
import "@fontsource-variable/red-hat-mono";
import "./styles.css";
import { App } from "./app";

render(<App />, document.getElementById("root")!);
