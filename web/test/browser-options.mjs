// Use an installed browser in CI/remote verification without requiring a
// desktop Chrome installation. Production application code does not import it.
export const browserOptions = {
  headless:true,
  ...(process.env.RELAY_BROWSER_PATH ? {executablePath:process.env.RELAY_BROWSER_PATH} : {channel:'chrome'}),
  ...(process.env.RELAY_BROWSER_SINGLE_PROCESS ? {args:['--single-process','--no-zygote','--disable-gpu']} : {}),
};
