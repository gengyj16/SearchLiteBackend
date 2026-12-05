import { createHandler } from "../lib/app.mjs";

const handler = createHandler();

export default async (req, context) => handler(req, context);

export const config = {
  path: ["/healthz", "/api/*", "/submit"],
};
