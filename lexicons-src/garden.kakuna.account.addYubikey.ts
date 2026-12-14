import { lx } from 'prototypey';

import { changeErrors, changeFields } from './shared.ts';

export const gardenKakunaAccountAddYubikey = lx.lexicon('garden.kakuna.account.addYubikey', {
	main: lx.procedure({
		description:
			"Adds a YubiKey that types one-time passwords. Signing in then needs a code from it in place of an emailed code. The account's first authenticator app or YubiKey also creates backup codes.",
		input: {
			encoding: 'application/json',
			schema: lx.object({
				...changeFields,
				name: lx.string({ maxLength: 640, maxGraphemes: 64 }),
				otp: lx.string({ required: true, maxLength: 64, description: 'A code the key typed.' }),
				aesKey: lx.string({
					maxLength: 64,
					description:
						"The slot's secret key, 32 hexadecimal characters, for a slot programmed with one. Without it, the key is checked with Yubico, which needs yubicoCloud.",
				}),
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
		errors: [
			{ name: 'InvalidNewCode', description: 'The code is not from this key, or Yubico did not accept it.' },
			{ name: 'AlreadyAdded' },
			{ name: 'YubicoNotConfigured', description: 'There is no aesKey and this server does not check keys with Yubico.' },
			...changeErrors,
		],
	}),
});
