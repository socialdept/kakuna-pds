import { lx } from 'prototypey';

import { changeErrors, changeFields, empty } from './shared.ts';

export const gardenKakunaAccountRemoveTwoFactor = lx.lexicon('garden.kakuna.account.removeTwoFactor', {
	main: lx.procedure({
		description: 'Removes an authenticator app or YubiKey. Removing the last one also removes the backup codes.',
		input: {
			encoding: 'application/json',
			schema: lx.object({ ...changeFields, methodId: lx.string({ required: true, maxLength: 32 }) }),
		},
		output: empty,
		errors: [{ name: 'NotFound' }, ...changeErrors],
	}),
});
