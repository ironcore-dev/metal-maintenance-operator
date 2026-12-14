# Documentation development

## Local development

Start the VitePress development server with Docker:

```sh
make startdocs
```

The target builds the documentation image, installs the locked npm dependencies inside the container, and mounts the repository for hot reload. No local Node.js installation is needed.

Open `http://localhost:5173/metal-maintenance-operator/`. Stop the server with Ctrl-C.

Remove the local documentation image with:

```sh
make cleandocs
```

## Production build

Build and preview the production site entirely in Docker:

```sh
docker run --rm -it -p 4173:4173 -v "$PWD:/app" -w /app node:24-alpine \
  sh -c "npm ci && npm run docs:build && npm run docs:preview -- --host 0.0.0.0"
```

Open `http://localhost:4173/metal-maintenance-operator/`. Pull requests run the same production build without deploying it; pushes to `main` publish the site to GitHub Pages.

## API reference

Generate the API reference after API changes with:

```sh
make docs
```

Do not edit `docs/api-reference/api.md` directly because this target overwrites it.
