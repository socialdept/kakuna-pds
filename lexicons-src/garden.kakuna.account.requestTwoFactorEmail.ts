import { lx } from 'prototypey';

import { did, empty } from './shared.ts';

export const gardenKakunaAccountRequestTwoFactorEmail = lx.lexicon('garden.kakuna.account.requestTwoFactorEmail', {
	main: lx.procedure({
		description:
			'Emails a sign-in code to an account that signs in with emailed codes. The code confirms adding its first authenticator app or YubiKey.',
		input: { encoding: 'application/json', schema: lx.object({ did: did() }) },
		output: empty,
	}),
});
