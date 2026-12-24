# Frozen: original Node.js backend

This folder is a reference copy of the original Node/TypeScript control plane.
It is **not maintained and not run**. The live backend is `../control-plane-go/`.

- Frozen at git tag `node-final`.
- It needs RabbitMQ and MinIO, which the current docker-compose no longer has. To run it for
  comparison, check out `node-final` (`git show node-final:control-plane/docker-compose.yml`).
- Do not run `npm run prisma:migrate` against the live database: goose
  (`control-plane-go/migrations`) owns the schema now.
