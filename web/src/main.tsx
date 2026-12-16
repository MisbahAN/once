import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { Demo } from "./Demo";
import { Landing } from "./Landing";
import "./styles.css";

const root = document.getElementById("root");
if (root) {
  createRoot(root).render(
    <StrictMode>{location.pathname.startsWith("/demo") ? <Demo /> : <Landing />}</StrictMode>,
  );
}
