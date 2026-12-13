// A `?worker` import is a worker constructor Vite bundles from the module
// named (in code/monaco.ts, Monaco's own workers). Vite and Vitest both
// resolve the suffix.
declare module '*?worker' {
  const workerConstructor: {
    new (): Worker;
  };
  export default workerConstructor;
}
