import { lx } from 'prototypey';

export const gardenKakunaAccountDefs = lx.lexicon('garden.kakuna.account.defs', {
	twoFactorMethod: lx.object({
		methodId: lx.string({ required: true, maxLength: 32 }),
		kind: lx.string({ required: true, maxLength: 16, knownValues: ['totp', 'yubikey'] }),
		name: lx.string({ required: true, maxLength: 640, maxGraphemes: 64 }),
		createdAt: lx.string({ required: true, format: 'datetime' }),
		lastUsedAt: lx.string({ format: 'datetime' }),
	}),
});
