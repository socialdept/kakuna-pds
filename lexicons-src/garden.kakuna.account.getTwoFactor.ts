import { lx } from 'prototypey';

import { did } from './shared.ts';

export const gardenKakunaAccountGetTwoFactor = lx.lexicon('garden.kakuna.account.getTwoFactor', {
	main: lx.query({
		description: "The account's second factors. Called by the account pages with the account signed in on the device.",
		parameters: lx.params({ did: did() }),
		output: {
			encoding: 'application/json',
			schema: lx.object({
				methods: lx.array(lx.ref('garden.kakuna.account.defs#twoFactorMethod'), { required: true }),
				emailCodes: lx.boolean({ required: true, description: 'Whether signing in needs an emailed code.' }),
				backupCodesRemaining: lx.integer({ required: true, minimum: 0 }),
				yubicoCloud: lx.boolean({
					required: true,
					description: 'Whether this server checks factory YubiKeys with Yubico. Without it, a YubiKey needs a slot programmed with a secret key.',
				}),
			}),
		},
	}),
});
