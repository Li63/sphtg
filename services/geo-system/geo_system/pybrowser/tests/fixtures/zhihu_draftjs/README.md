# Local Draft.js fixture

This optional test fixture uses the actual Draft.js editor without opening Zhihu or touching the system clipboard. From this directory:

```sh
npm install --no-package-lock --ignore-scripts
npm run build
```

Then run `pytest tests/test_zhihu_body_format.py` from `geo_system/pybrowser`. The fixture test skips when `bundle.js` is absent. `node_modules` and the generated bundle are ignored; these packages are not production dependencies.
