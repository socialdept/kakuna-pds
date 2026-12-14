import { lx } from 'prototypey';

import { did } from './shared.ts';

export const gardenKakunaAccountStartTotp = lx.lexicon('garden.kakuna.account.startTotp', {
	main: lx.procedure({
		description: 'Makes a new authenticator app secret. Nothing is stored until addTotp sends it back with a code from the app.',
		input: { encoding: 'application/json', schema: lx.object({ did: did() }) },
		output: {
			encoding: 'application/json',
			schema: lx.object({
				secret: lx.string({ required: true, maxLength: 128, description: 'The secret in base32, for typing into the app.' }),
				uri: lx.string({ required: true, format: 'uri', description: 'An otpauth URI with the secret.' }),
				qrCode: lx.string({ required: true, description: 'The URI as a QR code, a PNG data URL.' }),
			}),
		},
	}),
});
