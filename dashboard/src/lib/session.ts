import { createClient, recalibrate, linkBridge, setInterfaceModule, updateBridge } from './api.ts';
import { auth } from './auth.svelte.ts';
import { bridgeImage } from './backup.ts';
import type { BridgeLink, Network } from './esp32.ts';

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

/** Updates the firmware of the radio bridge, and moves it to the network. A refusal stays with the caller, like calibrateAgain. */
export const updateBridgeFirmware = (wifi?: Network) => updateBridge({ token: () => auth.token }, wifi);

/** The firmware for a board at this computer, and the move of the add-on to its Wi-Fi link. */
export const readBridgeImage = (chip: string) => bridgeImage(chip, { token: () => auth.token });
export const moveToBridge = (link: BridgeLink) => linkBridge(link, { token: () => auth.token });
