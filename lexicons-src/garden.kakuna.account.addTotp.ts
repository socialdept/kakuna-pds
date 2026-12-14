import { lx } from 'prototypey';

import { changeErrors, changeFields } from './shared.ts';

export const gardenKakunaAccountAddTotp = lx.lexicon('garden.kakuna.account.addTotp', {
	main: lx.procedure({
		description:
			"Adds an authenticator app. Signing in then needs a code from it in place of an emailed code. The account's first authenticator app or YubiKey also creates backup codes.",
		input: {
			encoding: 'application/json',
			schema: lx.object({
				...changeFields,
				name: lx.string({ maxLength: 640, maxGraphemes: 64 }),
				secret: lx.string({ required: true, maxLength: 128, description: 'The secret startTotp made.' }),
				code: lx.string({ required: true, maxLength: 16, description: 'A code from the app for the new secret.' }),
			}),
		},
		output: {
			encoding: 'application/json',
			schema: lx.object({
				method: lx.ref('garden.kakuna.account.defs#twoFactorMethod', { required: true }),
				backupCodes: lx.array(lx.string({ maxLength: 16 }), {
					description: 'Only for the first method. Shown once, they are not stored in a readable form.',
				}),
			}),
		},
		errors: [{ name: 'InvalidNewCode', description: 'The code does not match the new secret.' }, ...changeErrors],
	}),
});
