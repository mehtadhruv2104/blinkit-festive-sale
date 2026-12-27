// The whole Railway project as code. Applied with `railway config apply`
// (see .github/workflows/railway.yml); Railway does not read this file during deploys.
import { defineRailway, github, postgres, project, redis, service } from "railway/iac";

export default defineRailway(() => {
  const db = postgres("Postgres");
  const cache = redis("Redis");

  const app = service("app", {
    source: github("mehtadhruv2104/blinkit-festive-sale", { branch: "main" }),
    build: { builder: "DOCKERFILE", dockerfilePath: "Dockerfile" },
    healthcheck: "/healthz",
    healthcheckTimeout: 120,
    env: {
      DATABASE_URL: db.env.DATABASE_URL,
      REDIS_URL: cache.env.REDIS_URL,
      PORT: "8080",
      // Generated once per environment and kept on later applies.
      INTERNAL_TOKEN: { generator: "${{secret(32)}}" },
      AUTH_SECRET: { generator: "${{secret(48)}}" },
    },
  });

  return project("blinkit-festive-sale", { resources: [db, cache, app] });
});
