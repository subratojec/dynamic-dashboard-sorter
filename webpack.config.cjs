const path = require('path');
const CopyWebpackPlugin = require('copy-webpack-plugin');
const pkg = require('./package.json');

module.exports = (_env, argv) => {
  const isProd = argv.mode === 'production';
  const today = new Date().toISOString().slice(0, 10);

  return {
    target: 'web',
    entry: {
      module: path.resolve(__dirname, 'src/module.ts'),
    },
    output: {
      path: path.resolve(__dirname, 'dist'),
      filename: '[name].js',
      library: {
        type: 'amd',
      },
      clean: false,
    },
    externals: [
      'lodash',
      'moment',
      'rxjs',
      'react',
      'react-dom',
      '@emotion/css',
      '@emotion/react',
      /^@grafana\/.*/,
    ],
    resolve: {
      extensions: ['.ts', '.tsx', '.js', '.jsx'],
      modules: [path.resolve(__dirname, 'src'), 'node_modules'],
    },
    module: {
      rules: [
        {
          test: /\.tsx?$/,
          exclude: /node_modules/,
          use: [
            {
              loader: 'ts-loader',
              options: {
                compilerOptions: {
                  noEmit: false,
                },
              },
            },
          ],
        },
      ],
    },
    plugins: [
      new CopyWebpackPlugin({
        patterns: [
          {
            from: 'src/plugin.json',
            to: 'plugin.json',
            transform(content) {
              return content
                .toString()
                .replace(/%VERSION%/g, pkg.version)
                .replace(/%TODAY%/g, today);
            },
          },
          { from: 'src/img', to: 'img', noErrorOnMissing: true },
          { from: 'README.md', to: 'README.md', toType: 'file' },
          { from: 'LICENSE', to: 'LICENSE', toType: 'file' },
          { from: 'CHANGELOG.md', to: 'CHANGELOG.md', toType: 'file' },
        ],
      }),
    ],
    devtool: isProd ? 'source-map' : 'eval-source-map',
  };
};
