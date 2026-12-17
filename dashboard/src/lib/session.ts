import { createClient, recalibrate, setInterfaceModule, updateBridge } from './api.ts';
import { auth } from './auth.svelte.ts';

/** The client of this page. It sends the stored token and reports a refusal to the auth store. */
export const api = createClient({
	token: () => auth.token,
	onUnauthorized: (sent) => auth.unauthorized(sent)
});

/**
 * Starts the receiver calibration again. It sends the stored token. A refusal stays with the caller:
 * it never reaches the auth store, so the token gate does not replace the page.
 */
export const calibrateAgain = () => recalibrate({ token: () => auth.token });

/** Sets the interface module id of a wall thermostat, or clears it with null. A refusal stays with the caller, like calibrateAgain. */
export const setModule = (ref: string, module: number | null, current?: number) =>
	setInterfaceModule(ref, module, { token: () => auth.token }, current);

/** Updates the firmware of the radio bridge. A refusal stays with the caller, like calibrateAgain. */
export const updateBridgeFirmware = () => updateBridge({ token: () => auth.token });
