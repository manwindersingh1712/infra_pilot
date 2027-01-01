let passed = 0;

// check runs one named check; a failure prints the name and stops the run.
export function check(name: string, fn: () => void | Promise<void>): Promise<void> {
  return Promise.resolve(fn()).then(
    () => {
      passed++;
    },
    (e) => {
      console.error(`FAIL ${name}`);
      throw e;
    }
  );
}

export function passedCount(): number {
  return passed;
}
