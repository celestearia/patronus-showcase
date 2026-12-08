import React from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { AuthGate } from "./AuthScreen";
import "./styles.css";

const root = document.getElementById("root");

if (!root) {
  throw new Error("Root element missing");
}

// AuthGate wraps App rather than living inside it, and the placement is load-bearing: App has five
// mount effects that fire before its single return, one of which POSTs a new chat session. An early
// return inside App would run all of that for somebody who has not signed in. See AuthScreen.tsx.
createRoot(root).render(
  <React.StrictMode>
    <AuthGate>
      <App />
    </AuthGate>
  </React.StrictMode>
);
